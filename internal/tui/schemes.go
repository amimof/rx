package tui

import "sort"

// DefaultScheme is the colorscheme of DefaultTheme, in the terminal's own
// ANSI colors.
const DefaultScheme = "default"

// palette is the part of a community colorscheme the editor uses. Colors
// are hex; the terminal's background is left alone, and only selBg is
// drawn as a background.
type palette struct {
	fg, comment, border, selBg                      string
	red, green, yellow, blue, magenta, cyan, orange string
}

// schemes are the colorscheme presets, from each project's palette. The
// bare name is the dark variant.
var schemes = map[string]palette{
	"catppuccin": { // mocha
		fg: "#cdd6f4", comment: "#6c7086", border: "#585b70", selBg: "#313244",
		red: "#f38ba8", green: "#a6e3a1", yellow: "#f9e2af", blue: "#89b4fa", magenta: "#cba6f7", cyan: "#94e2d5", orange: "#fab387",
	},
	"catppuccin-latte": {
		fg: "#4c4f69", comment: "#9ca0b0", border: "#acb0be", selBg: "#ccd0da",
		red: "#d20f39", green: "#40a02b", yellow: "#df8e1d", blue: "#1e66f5", magenta: "#8839ef", cyan: "#179299", orange: "#fe640b",
	},
	"tokyonight": { // night
		fg: "#c0caf5", comment: "#565f89", border: "#3b4261", selBg: "#283457",
		red: "#f7768e", green: "#9ece6a", yellow: "#e0af68", blue: "#7aa2f7", magenta: "#bb9af7", cyan: "#7dcfff", orange: "#ff9e64",
	},
	"tokyonight-day": {
		fg: "#3760bf", comment: "#848cb5", border: "#a8aecb", selBg: "#b7c1e3",
		red: "#f52a65", green: "#587539", yellow: "#8c6c3e", blue: "#2e7de9", magenta: "#9854f1", cyan: "#007197", orange: "#b15c00",
	},
	"gruvbox": { // dark, medium contrast
		fg: "#ebdbb2", comment: "#928374", border: "#665c54", selBg: "#3c3836",
		red: "#fb4934", green: "#b8bb26", yellow: "#fabd2f", blue: "#83a598", magenta: "#d3869b", cyan: "#8ec07c", orange: "#fe8019",
	},
	"gruvbox-light": { // medium contrast
		fg: "#3c3836", comment: "#928374", border: "#bdae93", selBg: "#ebdbb2",
		red: "#9d0006", green: "#79740e", yellow: "#b57614", blue: "#076678", magenta: "#8f3f71", cyan: "#427b58", orange: "#af3a03",
	},
	"everforest": { // dark, medium
		fg: "#d3c6aa", comment: "#859289", border: "#56635f", selBg: "#475258",
		red: "#e67e80", green: "#a7c080", yellow: "#dbbc7f", blue: "#7fbbb3", magenta: "#d699b6", cyan: "#83c092", orange: "#e69875",
	},
	"everforest-light": { // medium
		fg: "#5c6a72", comment: "#939f91", border: "#bdc3af", selBg: "#e6e2cc",
		red: "#f85552", green: "#8da101", yellow: "#dfa000", blue: "#3a94c5", magenta: "#df69ba", cyan: "#35a77c", orange: "#f57d26",
	},
	"kanagawa": { // wave
		fg: "#dcd7ba", comment: "#727169", border: "#54546d", selBg: "#2d4f67",
		red: "#e46876", green: "#98bb6c", yellow: "#e6c384", blue: "#7e9cd8", magenta: "#957fb8", cyan: "#7aa89f", orange: "#ffa066",
	},
	"kanagawa-lotus": {
		fg: "#545464", comment: "#8a8980", border: "#a09cac", selBg: "#c9cbd1",
		red: "#c84053", green: "#6f894e", yellow: "#77713f", blue: "#4d699b", magenta: "#624c83", cyan: "#597b75", orange: "#cc6d00",
	},
	"nord": {
		fg: "#d8dee9", comment: "#616e88", border: "#4c566a", selBg: "#434c5e",
		red: "#bf616a", green: "#a3be8c", yellow: "#ebcb8b", blue: "#81a1c1", magenta: "#b48ead", cyan: "#88c0d0", orange: "#d08770",
	},
	// Rosé Pine has no green or blue: foam, pine and rose take their place.
	"rose-pine": { // main
		fg: "#e0def4", comment: "#6e6a86", border: "#524f67", selBg: "#403d52",
		red: "#eb6f92", green: "#9ccfd8", yellow: "#f6c177", blue: "#31748f", magenta: "#c4a7e7", cyan: "#ebbcba", orange: "#ebbcba",
	},
	"rose-pine-dawn": {
		fg: "#575279", comment: "#9893a5", border: "#cecacd", selBg: "#dfdad9",
		red: "#b4637a", green: "#56949f", yellow: "#ea9d34", blue: "#286983", magenta: "#907aa9", cyan: "#d7827e", orange: "#d7827e",
	},
	"onedark": {
		fg: "#abb2bf", comment: "#5c6370", border: "#4b5263", selBg: "#3e4452",
		red: "#e06c75", green: "#98c379", yellow: "#e5c07b", blue: "#61afef", magenta: "#c678dd", cyan: "#56b6c2", orange: "#d19a66",
	},
}

// theme styles every role from p, the way DefaultTheme does with the ANSI
// colors.
func (p palette) theme() Theme {
	return Theme{
		RoleHead:        {Fg: p.fg, Bold: true},
		RoleFlag:        {Fg: p.blue},
		RoleValue:       {Fg: p.green},
		RoleArg:         {Fg: p.yellow},
		RoleSel:         {Fg: p.cyan, Bold: true},
		RoleSpinner:     {Fg: p.green},
		RoleDim:         {Fg: p.comment},
		RoleErr:         {Fg: p.red},
		RoleBorder:      {Fg: p.border},
		RolePrompt:      {Fg: p.green, Bold: true},
		RoleInputPrompt: {Fg: p.fg, Bold: true},
		RoleFocus:       {},
		RoleLink:        {Underline: true},
		RoleMatch:       {Fg: p.orange, Bold: true, Underline: true},
		RoleSelLine:     {Bg: p.selBg},
		RoleUpdate:      {Fg: p.green},

		RoleHlCommand:    {Fg: p.green},
		RoleHlPrecommand: {Fg: p.green, Underline: true},
		RoleHlKeyword:    {Fg: p.magenta, Bold: true},
		RoleHlOption:     {Fg: p.blue},
		RoleHlString:     {Fg: p.yellow},
		RoleHlVariable:   {Fg: p.cyan},
		RoleHlSubst:      {Fg: p.magenta},
		RoleHlOperator:   {Fg: p.fg, Bold: true},
		RoleHlRedirect:   {Fg: p.magenta},
		RoleHlAssign:     {Fg: p.cyan},
		RoleHlGlob:       {Fg: p.blue, Bold: true},
		RoleHlComment:    {Fg: p.comment},
	}
}

// Scheme returns the theme of the named colorscheme, and whether there is
// one by that name.
func Scheme(name string) (Theme, bool) {
	if name == DefaultScheme {
		return DefaultTheme(), true
	}
	p, ok := schemes[name]
	if !ok {
		return nil, false
	}
	return p.theme(), true
}

// SchemeNames returns the colorschemes, DefaultScheme first, then sorted.
func SchemeNames() []string {
	names := make([]string, 0, len(schemes))
	for n := range schemes {
		names = append(names, n)
	}
	sort.Strings(names)
	return append([]string{DefaultScheme}, names...)
}
