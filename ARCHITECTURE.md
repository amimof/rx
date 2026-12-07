## Overview

rx is one Go binary plus a ~240-line zsh widget (bash and fish have their own widgets; see [bash](#bash) and [fish](#fish) at the end, the rest describes zsh). The widget is embedded in the binary and printed by `rx init zsh`. At runtime they are **two processes connected by a coprocess pipe**. The **Go side** does almost everything: parsing, classification, history, the TUI, and the plugins. The **zsh side** does two things only Go can't: it reads and writes the live `$BUFFER`, and it runs zsh's own completion system.

## Where zsh ends and Go begins

### 1. Bootstrap: Go prints zsh
- `eval "$(rx init zsh)"` → `newInitCmd` (`cmd/rx/init.go`) → `zsh.Script(opts)` (`internal/shell/zsh/zsh.go`).
- `rx.zsh` is compiled into the binary with `//go:embed`. Go prepends `typeset -g _rx_bin='/abs/path/to/rx'`, so the widget always calls the same binary that generated it, plus `_rx_key` and `_rx_log` from the config.
- **Config** (`internal/config`): viper reads `~/.config/rx/config.yaml`, and `RX_*` environment variables override it. The widget key and log file are baked in by `rx init`, where `RX_KEY`/`RX_LOG` set in the shell still win at bind time. The editor keymap (`tui.Keymap`) and color theme (`tui.Theme`) are loaded by `rx edit`. The theme starts from the `colorscheme` preset (`tui.Scheme`, `internal/tui/schemes.go`: one `palette` per community scheme, mapped onto every role by `palette.theme`), and the file's `theme` roles replace its roles. The CLI is built with cobra (`cmd/rx/*.go`, one file per command).
- After that, everything in `internal/shell/zsh/rx.zsh` runs inside your interactive shell.

### 2. Key press: zsh starts Go
`rx-edit` (`rx.zsh:155`) is the ZLE widget bound to Ctrl-X Ctrl-X by `rx-bind`. It:
- Exports state that Go can't get any other way:
  - `RX_ALIASES`: escaped `name=value` lines taken from `$aliases`
  - `RX_HISTFILE`
  - `RX_COPROC=1`
- Runs `coproc rx edit --cursor $CURSOR -- "$BUFFER"` (`rx.zsh:181`) and sends stderr to `~/.cache/rx/rx.log`.
- Sets `nomonitor` so the coprocess stays in the shell's process group and can read the terminal.

### 3. The boundary: a line protocol over the coprocess pipes
Go's stdout is a request channel to zsh, and its stdin carries zsh's replies. The TUI does **not** draw on stdout. It opens `/dev/tty` directly (`main.go:239`). The protocol is documented at `internal/complete/zsh/zsh.go:4-16`:

| Direction | Message | Handled by |
|---|---|---|
| rx → zsh | `INFO <word> <marker…>` | `_rx_info`: alias expansion, `$_comps[cmd]`, and the first marker (e.g. `__complete` for cobra) found in that function |
| rx → zsh | `COMPLETE <line>` | `_rx_complete`: runs real zsh completion and streams back `C`/`M` lines, then `END` |
| rx → zsh | `FORGET <line…>` | `_rx_forget`: drops lines rx deleted from `$HISTFILE` from the history list (see [Deleting history](#deleting-history-actdelete)), then `END` |
| rx → zsh | `DONE <cursor> <line> [run]` | sets `BUFFER`/`CURSOR`, ends the loop; with `run` (Ctrl-E) it then calls `zle accept-line` |
| rx → zsh | `CANCEL` / `ERROR <msg>` | restores the original buffer, optionally `zle -M` |

The fields are tab-separated and escaped the same way on both sides: `_rx_esc`/`_rx_unesc` in zsh, `complete.Escape`/`Unescape` in Go. The Go client is `zsh.Client` (`internal/complete/zsh/zsh.go:33`). It serializes requests with a mutex, because zsh can only run one completion at a time. If a request times out, the client is "poisoned" and the zsh backend is turned off for the rest of the session.

### 4. The clever zsh part: capturing completions
`_rx_complete` sets `BUFFER` to the synthesized line and calls `zle _rx_capture`. This is a completion widget (`zle -C`) that runs `_main_complete` while two functions are temporarily replaced:
- `compadd` → `_rx_compadd` (`rx.zsh:42`) records matches, descriptions and tags into `_rx_hits`/`_rx_descs`/`_rx_tags`. It still calls `builtin compadd` so completion functions behave normally.
- `_message` → `_rx_message` captures message text.

Then `compstate[insert]`/`list` are cleared so nothing gets shown or inserted. Context-specific `zstyle`s on `:completion:_rx_capture:*` turn off warnings and prompts without changing your own styles. The result is the same candidates that Tab would give you, including your aliases, env and zstyles.

### 5. Exit: zsh cleans up
`coproc :` closes the old pipes and `wait` reaps the process (`rx.zsh:202`). If no `DONE` arrived, the original buffer is restored. `zle reset-prompt` redraws the prompt.

## Go internals (everything inside `rx edit`)

1. **Parse** (`internal/parse`): tokenizes the buffer into segments (pipelines/`&&` etc.). `SegmentAt(pos)` picks the segment under the cursor.
2. **Specs/plugins** (`internal/spec`, `plugins/*.yaml`): bundled YAML via `embed.FS`, plus `~/.config/rx/plugins/`. Defines flags (value or bool, mutex), positionals, providers and transforms.
3. **Classify** (`spec/classify.go`): turns the segment into a `model.Command` of typed **slots** (`Positional`, `Flag`, `Bool`; `model/model.go:46`), resolving aliases. When no spec exists, history is used to guess which flags take values.
4. **History** (`internal/history`): indexes `$HISTFILE` into per-command/per-slot values ranked by frequency and recency. It also keeps every distinct whole line (`Index.Lines`: count, last time and `Seq`, the position of its last use, so recency works in history files without times) for history search. It's cached on disk and keyed by a salt built from specs and aliases (`main.go:177`).
5. **Engine** (`internal/engine/engine.go`): for each focused slot it picks one backend (`backendFor`, line 175):
   - a YAML **provider** (a shell script) if the spec defines one;
   - **cli**: runs the command's own completion through its CLI framework's protocol (`internal/complete/cli`: cobra's `cmd __complete …`, clap's `COMPLETE=fish cmd -- …`). The protocol is pinned by the plugin's `cli:` or detected from the marker zsh's `INFO` found in the completion function (e.g. kubectl);
   - otherwise **zsh**, i.e. the coprocess round-trip above.
   
   Results come from a disk cache first (stale-while-revalidate, 30s TTL), with a 2s timeout.
6. **TUI** (`internal/tui`): the slot editor on `/dev/tty`. It merges history and completion candidates, does fuzzy search, and applies plugin transforms (`internal/transform`, e.g. the Ctrl+A toggle).
   - **Selection**: the typed text is the value. Typing filters the list but only selects a candidate that matches exactly (`typedSel`). ↓/Ctrl-N picks a row, and ↑ from the top row goes back to the typed text. The `+ flag` slot selects the best match instead, since flag names are rarely typed in full. A row the user moved to stays selected as more candidates arrive.
   - **Linking** (`ActLink`, Ctrl+Q): `toggleLink` records the IDs of the other slots whose value equals the focused slot's in `linked`. The preview shows the pending value in them too, styled with the `link` role, and `pending` applies it to them on its copy. `commit` writes the value to the focused and linked slots with one undo entry and one `settle`, then ends the link. Keys that only pick or filter (↑/↓, clear, source) keep it; `refocus` and every other key drop it without writing.
   - **Zoom** (`ActZoom`, Ctrl+F; `zoom.go`): `part.Parse` (`internal/part`) splits the pending or current value into parts, tried as a URL, `[user@]host[:port]`, `key=value`, a comma list, a slash path, then on common delimiters. Separators are `Fixed` parts, and joining all parts gives the value back exactly. `zoomState` holds the split and the part being edited. The query and list then work on that part: the slot keys (Tab/Shift-Tab) write it into the split and move to the next or previous part, wrapping around, and `loadZoom` lists the same named part of the slot's history and spec values that split as the same `Kind`, with no engine request. While zoomed, `value()` is the rebuilt string, so `commit`, undo, linking and live rules work unchanged. Ctrl+F or Enter commits and zooms out, Esc leaves without committing, and `refocus` always ends it. `renderZoomed` highlights the part in the preview, shifted by one for a quoted value.
       - **Quoting** (`ActQuote`, Ctrl+Y): `Slot.Quote` is `'`, `"` or 0 (quote only if needed), and `Slot.Render` writes the value with `parse.QuoteAs`. Classify takes it from the source: `parse.Word.Quote` for a word that is one quoted string, or `parse.QuoteOf` on the text after `--x=` or `-x`. That way an edited value keeps its quotes. `cycleQuote` commits first, as transforms do, then moves through `'`, `"`, 0 and skips any style that writes the value as it already appears. `QuoteAs` falls back from `"` to `'` for a value with `!`. Dynamic words get no `Quote`, since their `Value` holds their quotes.
   - **Insert** (`ActInsert`, Alt+I; `insert.go`): `insertIn` loads the pending value, else the slot's value, or the zoomed part, into the query, and `insertState` holds a cursor into it (in runes). While it is set, `insertKey` runs before zoom, transforms and actions. The `readline` table of cursor and kill keys (Ctrl+A/E/B/F/W/U/K, Alt+B/F, arrows, Home/End) edits the query, typing inserts at the cursor, and other keys do nothing except pick (↑/↓), link, cancel and the slot keys. The slot keys leave insert mode and then run as usual, so they commit or move to the next part. A row picked with ↑/↓ becomes the text on the next edit (`adoptSel`). Since the query is still the value, filtering, `value()`, live rules and the preview work unchanged. Alt+I or Enter applies (`commit`, or `zoomWrite` into the split while zoomed) and stays on the slot or part, and Esc discards. `refocus` always ends it. The cursor is drawn in the input line and, via `insertOffset` (shifted by one for a quoted value), in the preview.
    - **Initial focus**: `initialFocus` walks the plugin's `focus:` list, or the config's `focus` if the plugin has none. The `last` entry resolves to `Options.LastFocus`, the slot key that `internal/focus` keeps per command name in `~/.cache/rx/focus.json`. The model records the ID of the slot the user last edited (`edited`, set by `commit`, transforms and cycles). `Outcome.Focus` returns its key, or else the focused slot's key. `rx edit` saves that key on accept, never on cancel. With `focus_last: false` (`RX_FOCUS_LAST`), `rx edit` doesn't open the store, so `last` resolves to nothing and is skipped, and nothing is saved.
   - **Rendering**: `View` draws a box (`box`) laid out like fzf. From the top it has:
     - the preview: the command, highlighted by `internal/highlight` as history search does, with the focused slot on the `sel-line` background (`styles.active`, applied with `onActive`). `previewFocus` builds a part per slot (`slotPart`), highlights their text joined as one line (cached in `hlLine`/`hlKinds`) and paints each part from its share of the kinds with `paintRuns`, layering the focused, linked and zoomed states and the insert cursor on top. Placeholders (`<name>`, `+flag`) aren't command text and keep their slot-kind color;
       The `prompt` symbol (`Options.Prompt`, green by default) leads its first line, and the lines it wraps onto are indented to match (`commandPrompt`);
     - the input line: the `input_prompt` symbol (`Options.InputPrompt`, `:` by default) and the query;
     - a separator (`edge`) with the slot's label (kind, zoomed part, active source, links, insert) at the left and the count of listed out of all candidates at the right. The count wins when space is short.
     - the list, the status lines, and the key legend.
     
     `edge` also draws the bottom border with the version. The insert-mode cursor is reversed (`cursorIn`) so it stands out from the highlight. With `legend: false` (`RX_LEGEND`, `Options.HideLegend`) the legend and its separator are left out, plugin shortcuts included. `box` writes `rx <version>` (`Options.Version`, from `main.version`) into the bottom border near its right corner, if it fits. A newer release (`Options.Latest`) follows it as `→ v0.5.0` in the `update` role, and is the first thing dropped when space is short. **Update check** (`internal/update`, `cmd/rx/update.go`): rx starts on every key press, so the network is never on the startup path. `session.updates` reads `~/.cache/rx/update.json` for `Latest`, and only if that check is older than a day starts `update.Check`, which asks GitHub's `releases/latest` API in a goroutine (3s timeout) and saves the answer. A failed request still records the time, so an offline machine doesn't retry on every start. The goroutine's channel is `Options.Updates`; `waitLatest` turns its value into a `latestMsg` that updates the border while the editor is open. A session starts one check at most, so search followed by edit doesn't ask twice. Only release builds (`update.Release`) with `update_check` on check. `rx doctor` refreshes synchronously, and `--version` adds the cached result through a template func. The preview is wrapped with `cellbuf.Wrap`, not `ansi.Wrap`, which ends styles at each line break and restarts them on the next line. A long focused value therefore stays highlighted on every line, and its color doesn't run into the border. List rows are drawn by `row.go`, which history search shares:
     - `paintText` styles a value per character, with `match` on fuzzy-matched characters.
     - `listRow` adds the `>` marker and right-aligns a dimmed note at the far edge: the candidate's sources here, a line's age in search. On the selected row it puts the `sel-line` background on every part.
     - The description goes after the value, cut short so the sources keep their place.
   - **Height**: bubbletea's inline renderer drops lines from the top of a view taller than the terminal. `fit` prevents that by shrinking the list to 3 rows, then dropping the legend, then shrinking the list to 1 row, then clipping the preview. `window` keeps the preview lines ending at the focused slot and marks the hidden ones with `…`. The borders, input line, separator and status lines are always shown. `fit` works against `limit`, the terminal height lowered to the configured `height` (`RX_HEIGHT`, `Options.Height`): a number of lines, or a percentage of the terminal height. When a height is set, the list may grow past its default 8 rows to fill it. If the terminal reports no height, only a height in lines limits the view.
   - **Rules** (`internal/rule`): a plugin's `rules` are conditional transformations, e.g. kubectl's "logs removes the resource". `rule.Init` records which rules hold when the editor opens, so those don't fire. After every edit (a committed value, a transform, an added or dropped slot) the TUI calls `rule.Settle`. It reverts active rules whose conditions no longer hold, newest first, and fires rules whose conditions have just started to hold. It repeats until nothing changes, at most 10 rounds. An active rule is judged on a copy of the command with its own changes reverted, so removing the slot it tested doesn't undo it. Firing records each slot it touched (`Activation`): the slot it added, the old slot for a changed value, or a removed slot with the IDs of its neighbours. Slots carry an `ID` so the record survives other slots moving. Reverting restores from that record, but leaves a slot alone if the user has changed it since: an edited value, a deleted slot, or a removed slot the user added back. `Command.Extract`/`Insert` keep positional indexes right as positionals are removed and restored. Every edit pushes the command and the rule state onto an undo stack (`ActUndo`).
     With `rules: live` (`Options.Rules`), `pending` also runs the rules on a copy of the command and rule state with the focused slot's pending value (the selected row or typed text) written in, and `previewFocus` and the notice render that copy. It is computed on demand, so it follows the query, the selection and arriving candidates without being refreshed. Committing applies the same edit to the real command, so the result matches the preview. `commit` only settles on commit, and `off` turns `settle` and `pending` off.
7. **Render and splice**: `Command.Render()`, then `line.Splice(seg, …)` puts the edited segment back into the full buffer. The cursor position is converted back to characters and sent as `DONE`.

## History search (`rx search`)

`rx-search` is a second widget, bound only when `search.key` (`RX_SEARCH_KEY`) is set. Each shell's loop is shared by both widgets: `_rx_run <subcommand>` in zsh, `_rx_widget`/`_rx_session` in bash and `_rx_widget` in fish. The loop first writes the session's history to the file (zsh `fc -AI` unless `INC_APPEND_HISTORY`/`SHARE_HISTORY` already does, bash `history -a`, fish `history save`). The widgets differ in two ways:
- `rx-search` accepts an empty buffer.
- The key is bound in emacs and vi insert mode only, so vi command mode keeps Ctrl-R.

In bash the key is a macro over a third internal sequence, `\C-x\C-^s`, followed by `\C-x\C-^a`, so Ctrl-E can run the line.

`rx search` (`cmd/rx/search.go`) loads the same environment and history index as `rx edit` and runs `tui.RunSearch` (`internal/tui/search.go`) on `Index.Commands`. That model is separate from the editor's, but it draws in the same `frame` (`box`, `fit`, `limit`, version label), so `height`, `legend`, `prompt` and the theme apply. It has no preview. As in fzf, the box starts with the input line, followed by the separator labelled `history` with the count. It fuzzy-matches with sahilm/fuzzy. Rows are ranked by score plus ten times frecency, and ties keep recency order. With no query, rows are in recency order. Its keys are a separate `Keymap` (`DefaultSearchKeys`, `search.keys` in the config), since `Tab` means `edit` there and `next-slot` in the editor.

**Highlighting** (`internal/highlight`): `Line(cmd, shell)` returns one `Kind` per byte.
- It parses with mvdan.cc/sh, comments kept. Every line is tried with the bash variant, and zsh lines also with the zsh variant.
- `syntax.Walk` visits outer nodes before inner ones, so painting byte ranges as it goes lets nested text keep its own kind. For example, `$x` inside `"…"` stays a variable. Substitutions reset their inside first, so the inner command is highlighted on its own.
- Lines the parser rejects, or that make it panic (`FuzzLine` found such inputs; `parse` recovers), go through `scan`. That is a word scanner for fish syntax and unfinished lines.
- The search caches kinds per line and builds styled runs per character. The kind's `hl-*` style comes first, then `match` is inherited on top for matched characters, then `sel-line` for the selected row. Runs end at newlines, because lipgloss pads multi-line text into a block.

The outcome is handled by `cmd/rx/search.go`:
- Accept or run sends `DONE` directly.
- `edit` calls `session.edit`, the same code `rx edit` runs, on the picked line with the cursor at its end. The search view is empty on quit, so the editor's inline program starts on a clean area.
- The widget is still serving requests, so the editor's shell completion works unchanged. If a line was deleted during the search, the environment is loaded again first, so the editor's index doesn't have it.

## Deleting history (`ActDelete`)

Alt-X deletes from the shell's history: in search the picked line (`history.ExactLine`), in the editor every line that gave the focused slot the selected history value (`history.SlotValue`, which parses and classifies each entry as `Index.add` does, with the same classifier, so it finds exactly the lines behind the candidate). Both go through `session.forget` (`cmd/rx/edit.go`):
1. `history.Rewrite` runs the shell's `Deleter` (`Shell.DeleteHistory`) over the whole file and replaces it through a temporary file. A deleter shares its format's record splitter (`internal/history/records.go`) with the reader, so they decode entries the same way. It drops the matching records and keeps every other byte as it was, and returns the distinct commands removed.
2. `history.DropCache` removes the cached index, which `Load` would otherwise only invalidate once the file shrank.
3. Under the widget, `FORGET <line…>` asks the shell to drop the commands from its in-memory history, so Up doesn't recall them and the shell doesn't write them back on exit. zsh can't delete single entries, so `_rx_forget` runs `fc -p $HISTFILE`, a new list read from the edited file (the loop flushed the session before rx started). Shrinking `HISTSIZE` and `fc -R` would not do, since zsh always keeps the newest entry. bash lists its history with a marker as `HISTTIMEFORMAT` to find each entry's first line, deletes the matches with `history -d` newest first, then `history -a`: `history -d` lowers the count of new entries bash appends on exit, though the entries were in the file already. `history -c` and `-r` would leave readline's history position at the start. fish runs `history delete --exact --case-sensitive`.

`Options.Forget` and `SearchOptions.Delete` run as `tea.Cmd`s, outside the event loop. The editor's `forgotMsg` handler drops the value from `Options.History` (`Index.Forget`) on the event loop, so it doesn't come back on refocus, and takes `history` off the row's sources, dropping the row if none are left. Other values' statistics still count the deleted lines until the next start rebuilds the index.

## Summary

```
.zshrc ──eval──> rx init zsh (Go) ──prints──> rx.zsh (embedded)
^X^X ──> rx-edit (zsh) ──coproc──> rx edit (Go: parse → classify → TUI on /dev/tty)
                    ^                    │
                    │   INFO / COMPLETE  │  (Go asks; zsh runs _main_complete with compadd hooked)
                    └──── C/M/I ... END ─┘
                    <── DONE / CANCEL / ERROR ── (zsh writes $BUFFER)
```

Apart from `search`, the other subcommands (`index`, `complete`, `rules`, `plugins`, `doctor`) are pure Go debugging tools. Without `RX_COPROC` the engine has no zsh client, so only provider completions and `cli` for plugins that pin a protocol work there. `rx-doctor` is a zsh wrapper that runs `rx doctor` and then adds the key-binding state, which only the shell can see.

The zsh side is tested by `internal/shell/zsh/zsh_test.go`. It uses `testdata/driver.zsh` and a `fake-rx` script that speaks the protocol.
- Each test's rc file writes the shell's pid to `<dir>/pid`. After `zpty -d`, which hangs up the shell without waiting, `finish` in the driver waits for that pid to exit. Otherwise the shell can still be writing to the test directory, e.g. bash saving its history on SIGHUP, while `t.TempDir` removes it.
- The end-to-end tests build `rx` themselves, so Go's test cache doesn't see that they depend on `internal/tui`. Run them with `-count=1` after TUI changes.

## bash

`rx init bash` prints `internal/shell/bash/rx.bash`. It speaks the same protocol over the same fifos. The bash-specific parts are:

- **Key binding**: `bind -x` can set `READLINE_LINE`/`READLINE_POINT` but can't accept the line. The user's key is therefore a readline macro that types two internal sequences. `\C-x\C-^e` runs `rx-edit`. `\C-x\C-^a` is rebound by `rx-edit` on every use, to `accept-line` after a DONE with `run` (Ctrl-E) and to `redraw-current-line` otherwise.
- **Completion capture** (`_rx_complete`): bash has no hookable completion widget, so the widget plays readline's part itself:
  - It splits the line into `COMP_WORDS` using `COMP_WORDBREAKS`.
  - It looks up `complete -p`. If there is no spec, it uses bash-completion's on-demand loader (`_comp_load`/`__load_completion`), then the `-D` default spec, which may return 124 to retry.
  - It sets the `COMP_*` variables, runs the `-F` function and the `-C` command, and passes the other options to `compgen`.
  - It applies the `-o default`/`dirnames`/`plusdirs` fallbacks. In command position it uses `compgen -c`.
  - `COMP_TYPE` is 37 (menu-complete) so cobra returns bare values. Bash completion has no descriptions or messages.
- **INFO markers**: framework markers live in helpers (cobra's `__start_X` calls `__X_get_completion_results`). So `_rx_marker` searches the completion function and every function reachable from it.
- **Process and terminal**:
  - `set +m` keeps rx in the shell's process group, and SIGPIPE is ignored while the widget runs. Both are restored afterwards.
  - The widget `wait`s for rx so the terminal is restored before readline redraws.
  - bash ≥ 5.1 clears the prompt line before a `bind -x` command and redraws it afterwards. Messages therefore show up above the prompt.
- **Cursor**: `READLINE_POINT` counts characters since bash 5.0. On bash 4.x the widget converts to and from bytes.
- **History**: the widget runs `history -a` first, because bash only writes `$HISTFILE` on exit. `history.ReadBash` reads plain files and `HISTTIMEFORMAT` files (`#<time>` lines, multi-line entries).

`internal/shell/bash/bash_test.go` drives an interactive bash through the same `driver.zsh`, now in `internal/shell/testdata/`.

## fish

`rx init fish | source` loads `internal/shell/fish/rx.fish`. It speaks the same protocol, but the transport differs:

- **Transport**: fish can't keep descriptors open (there is no `exec {fd}>file`), so the zsh/bash loop doesn't port. `rx-edit` runs one pipeline: `rx edit … <fifo | _rx_serve >fifo`. fish runs functions in pipelines inside the shell process, so `_rx_serve` can use `commandline`, `complete -C` and the session's state. rx is a foreground job and owns the terminal, so no job control tricks are needed. rx is started through `/bin/sh -c 'exec "$@" <fifo'`, because fish waits for a child to start before going on, and a child that opens the fifo before exec would block until fish opens the other end. That would deadlock.
- **Completion capture**: `complete --do-complete=LINE` gives exactly what Tab would, with descriptions (`value<TAB>description`).
- **INFO markers**: listing with `complete -c` doesn't autoload. `_rx_loadcomp` sources the command's completion file from `$fish_complete_path`, or fish 4's built-in copy via `status get-file`, but only when the command exists, because fish reports a missing command on the terminal. `_rx_marker` then searches `complete -c cmd` and every function reachable from it. cobra's `__complete` sits in a helper, and clap's `COMPLETE=fish` sits in the `-a` script. Because markers differ per shell, `cli.Protocol` has `Markers()`.
- **Key binding**: `bind -M default|insert`. DONE with `run` calls `commandline -f execute` directly. Caret notation is converted to raw bytes, which fish 3 and 4 both bind.
- **Aliases**: functions that `alias` created, recognised by their `alias name=value` description. Abbreviations are expanded before rx sees the line.
- **History**: `history.ReadFish` reads fish's YAML-like `- cmd:`/`  when:` file. The widget runs `history save` and exports the file named by `$fish_history`.

`internal/shell/fish/fish_test.go` uses the same driver. fish 4 waits for an answer to its Primary Device Attributes query at startup, which the driver sends. `--no-config` also turns on private mode, so the test config turns it off again.
