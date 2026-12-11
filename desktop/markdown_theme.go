// SPDX-License-Identifier: GPL-3.0-only
package desktop

import (
	"fmt"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
	"github.com/egoist/mygo/ui/markdown"
)

const readingFontSize float32 = 16
const readingCodeSize float32 = 14.5

// Prose stays neutral while emphasis follows the selected palette.
type markdownColors struct {
	text, muted, heading, strong, code, codeBG, link, panel, border s.Color
	syntax                                                          *editor.Theme
}
type markdownColorPair struct{ dark, light markdownColors }

func proseColors(text, muted, heading, strong, code, tint, link, panel, border string) markdownColors {
	colors := markdownColors{text: s.Hex(text), muted: s.Hex(muted), heading: s.Hex(heading), strong: s.Hex(strong), code: s.Hex(code), codeBG: s.Hex(tint).Alpha(0.045), link: s.Hex(link), panel: s.Hex(panel), border: s.Hex(border)}
	colors.syntax = readingSyntax(colors)
	// Keep body text neutral and use the palette accent for reading emphasis.
	colors.heading = colors.link
	colors.code = colors.link
	// Nonzero RGB prevents Markdown theme resolution from substituting a background.
	colors.codeBG = s.Hex("#ffffff").Alpha(0)
	if colors.panel.R < 128 {
		colors.text = s.Hex("#cccccc")
		colors.muted = s.Hex("#969da7")
	} else {
		colors.text = s.Hex("#343a43")
		colors.muted = s.Hex("#68717e")
	}

	return colors
}

func readingSyntax(colors markdownColors) *editor.Theme {
	syntax := editor.DefaultTheme(&ui.Theme{Dark: colors.panel.R < 128, Background: colors.panel, Text: colors.text, TextMuted: colors.muted, Accent: colors.link, Border: colors.border})
	syntax.Tokens[editor.TokenKeyword].Color = colors.link
	syntax.Tokens[editor.TokenType].Color = colors.heading
	syntax.Tokens[editor.TokenFunction].Color = colors.strong
	syntax.Tokens[editor.TokenNumber].Color = colors.code
	syntax.Tokens[editor.TokenComment].Color = colors.muted
	return syntax
}

// markdownPalettes holds the reading colours per palette index: the same value
// native-ui.json stores as "palette", so it must stay the same length and order
// as palettes.
var markdownPalettes = []markdownColorPair{
	{proseColors("#c9cbd0", "#9498a1", "#d7deed", "#d0d7e5", "#bac8df", "#8da5df", "#98b3e8", "#202228", "#30343e"), proseColors("#303642", "#6b7482", "#26354e", "#34435d", "#485d7c", "#597cb5", "#365fc4", "#eff2f7", "#d9dfea")},
	{proseColors("#cacdd4", "#959ba6", "#d9e0ee", "#d0d8e8", "#bdcbe2", "#829fdf", "#9bb6ed", "#20232a", "#303743"), proseColors("#303640", "#6d7582", "#28364e", "#34445f", "#4a5f80", "#6b8bc4", "#365ebd", "#eef2f8", "#d9e0eb")},
	{proseColors("#cecbc5", "#9b968d", "#dfd6c7", "#d8cfbf", "#c9bda7", "#c39b65", "#d2ae79", "#25221e", "#39332b"), proseColors("#3b362f", "#7b7267", "#4e3e29", "#564632", "#735f43", "#b08a51", "#8a6029", "#f7f3ec", "#e4dbcc")},
	{proseColors("#c5cdd2", "#8d9ca7", "#cee0e8", "#c9d9e1", "#b0cbd9", "#63b3d8", "#85bfd9", "#1d252b", "#2d3942"), proseColors("#2e3a41", "#687b85", "#264654", "#34505d", "#446b7a", "#4793b1", "#246b8e", "#edf4f7", "#d5e2e8")},
	{proseColors("#c6cec8", "#8e9e94", "#d0e0d5", "#cbdacf", "#b3cbbb", "#6fbf8f", "#8ac9a2", "#1e2721", "#303d34"), proseColors("#303b33", "#6a7d6e", "#2c4935", "#38533f", "#4a6c54", "#6b9e79", "#346e47", "#eff5f0", "#d8e4da")},
	{proseColors("#cdc9d5", "#9a91aa", "#ddd5ec", "#d5cde3", "#c6b9db", "#a68bea", "#bba2e6", "#25212d", "#393144"), proseColors("#38323f", "#7b6f88", "#49365c", "#514361", "#6b557f", "#9a7eb6", "#79529d", "#f4eff8", "#e1d8e9")},
	{proseColors("#d7dedc", "#9aa6a3", "#d8e5da", "#ccdace", "#b8cfbc", "#9dbb9f", "#9dbb9f", "#212122", "#303031"), proseColors("#202d28", "#59665f", "#202d28", "#202d28", "#25624a", "#25624a", "#25624a", "#fcfcf9", "#dce2d8")},
	{proseColors("#c9cbd0", "#9498a1", "#d7deed", "#d0d7e5", "#bac8df", "#e1e5ee", "#e1e5ee", "#202228", "#30343e"), proseColors("#303642", "#6b7482", "#26354e", "#34435d", "#485d7c", "#0f1115", "#0f1115", "#eff2f7", "#d9dfea")},
	{proseColors("#cccccc", "#969da7", "#d7dedc", "#d4d4d4", "#72bbb5", "#72bbb5", "#72bbb5", "#212122", "#303031"), proseColors("#343a43", "#68717e", "#252a37", "#252a37", "#176e69", "#176e69", "#176e69", "#ffffff", "#d9dce3")},
	{proseColors("#cccccc", "#969da7", "#d7dedc", "#d4d4d4", "#d69a9f", "#d69a9f", "#d69a9f", "#212122", "#303031"), proseColors("#343a43", "#68717e", "#252a37", "#252a37", "#a24753", "#a24753", "#a24753", "#ffffff", "#d9dce3")},
	{proseColors("#cccccc", "#969da7", "#d7dedc", "#d4d4d4", "#a8a9e0", "#a8a9e0", "#a8a9e0", "#212122", "#303031"), proseColors("#343a43", "#68717e", "#252a37", "#252a37", "#5557a0", "#5557a0", "#5557a0", "#ffffff", "#d9dce3")},
	{proseColors("#e8e2d8", "#ada497", "#e8e2d8", "#e8e2d8", "#c2a276", "#c2a276", "#c2a276", "#26231f", "#474137"), proseColors("#302d28", "#6e675d", "#302d28", "#302d28", "#80643e", "#80643e", "#80643e", "#fffdfa", "#ded7ca")},
	{proseColors("#cccccc", "#999999", "#e88ca9", "#e88ca9", "#a8d99f", "#e88ca9", "#8fb8f4", "#171717", "#30343e"), proseColors("#343434", "#686868", "#a43e60", "#a43e60", "#39713c", "#a43e60", "#315fa5", "#ffffff", "#d9dfea")},
}

// readingDarkSeeds and readingLightSeeds are what reading emphasis derives its
// accent from, in markdownPalettes order: pastels for dark surfaces, saturated
// inks for light ones.
var (
	readingDarkSeeds  = []string{"#8da5df", "#8da5df", "#e0a458", "#5b9cf6", "#57c98a", "#a78bfa", "#9dbb9f", "#a8bdd2", "#72bbb5", "#d69a9f", "#a8a9e0", "#c2a276", "#8da5df"}
	readingLightSeeds = []string{"#245fc2", "#245fc2", "#92530f", "#245fc2", "#217747", "#7042bd", "#25624a", "#536d87", "#176e69", "#a24753", "#5557a0", "#80643e", "#245fc2"}
)

// readingSeed keeps a seed table that fell behind the palette tables from
// panicking the render path.
func readingSeed(seeds []string, index int) string {
	if index >= 0 && index < len(seeds) {
		return seeds[index]
	}
	if len(seeds) > defaultPalette {
		return seeds[defaultPalette]
	}
	return "#8da5df"
}

func (a *desktop) readingColors() markdownColors {
	index := a.prefs.Palette
	if index < 0 || index >= len(markdownPalettes) {
		index = defaultPalette
	}
	if index == paletteOcean || index == paletteMeadow {
		index = paletteBlue // Retired preferences follow blue.
	}
	colors := markdownPalettes[index].light
	if a.currentPalette().dark {
		colors = markdownPalettes[index].dark
		colors.text = s.Hex("#d7dedc")
		colors.muted = s.Hex("#9aa6a3")
		colors.heading = s.Hex("#e5e5e5")
		seed := readingSeed(readingDarkSeeds, index)
		accent := s.Hex(seed)
		colors.strong = s.Hex("#d4d4d4").Mix(accent, 0.35)
		colors.code = accent.Mix(s.Hex("#ffffff"), 0.28)
		colors.link = accent.Mix(s.Hex("#ffffff"), 0.18)
		if index == paletteNative {
			colors.heading = s.Hex("#b8c9db")
			colors.strong = s.Hex("#e0e3e8")
		}
		if index == paletteAmber {
			colors.heading = s.Hex("#d7dedc")
			colors.strong = s.Hex("#c4b894")
			colors.code = s.Hex("#d4a574")
			colors.link = s.Hex("#f0b66c")
		}
	} else {
		colors.text = s.Hex("#252a37")
		colors.muted = s.Hex("#3a4154")
		colors.heading = s.Hex("#0f1219")
		colors.strong = colors.heading
		accent := readingSeed(readingLightSeeds, index)
		colors.code = s.Hex(accent)
		colors.link = colors.code
	}
	if index == paletteCodex {
		if a.currentPalette().dark {
			colors.text = s.Hex("#cccccc")
			colors.heading = s.Hex("#efaa87")
			colors.code, colors.link = s.Hex("#a8d99f"), s.Hex("#8fb8f4")
		} else {
			colors.heading = s.Hex("#99512f")
			colors.code, colors.link = s.Hex("#39713c"), s.Hex("#315fa5")
		}
		colors.syntax = readingSyntax(colors)
		if a.currentPalette().dark {
			colors.syntax.Tokens[editor.TokenKeyword].Color = s.Hex("#c5a3e8")
			colors.syntax.Tokens[editor.TokenType].Color = s.Hex("#c5a3e8")
			colors.syntax.Tokens[editor.TokenFunction].Color = s.Hex("#8fb8f4")
			colors.syntax.Tokens[editor.TokenNumber].Color = s.Hex("#efaa87")
			colors.syntax.Tokens[editor.TokenString].Color = s.Hex("#a8d99f")
		}
	}
	return colors
}

func readingSizes(body, code float64) (float32, float32) {
	if body == 0 {
		body = float64(readingFontSize)
	}
	if code == 0 {
		code = float64(readingCodeSize)
	}
	return float32(clampView(body, 16)), float32(clampView(code, 14.5))
}

// Use the native code renderer, including syntax, copy, wrapping and selection.
func (a *desktop) readingMarkdownOptions(scope ...string) *markdown.Options {
	options := &markdown.Options{Theme: &markdown.Theme{}, WrapCode: true}
	previewScope := fmt.Sprintf("markdown:%p", options)
	if len(scope) > 0 {
		previewScope = scope[0]
	}
	options.Code = map[string]func(*markdown.CodeBlockView){
		"mermaid": func(block *markdown.CodeBlockView) { a.mermaidView(block, previewScope) },
	}
	return options
}

// readingHeadingScales are the reading theme's heading sizes, relative to its body
// size, and readingLineHeight its line height. They live here because a block the
// find bar draws stands in for a Markdown one and must measure the same.
var readingHeadingScales = [...]float32{1.55, 1.32, 1.12, 1, 1, 1}

const readingLineHeight = 1.6

// readingCodeLineHeight is the reading theme's code line height, shared with the
// code blocks the find bar draws itself.
const readingCodeLineHeight = 1.5

func (a *desktop) configureReadingMarkdown(options *markdown.Options) {
	colors := a.readingColors()
	th := options.Theme
	// Chat code is reading text too; use the same font as prose.
	th.Font = nativeFontFamily()
	th.CodeFont = th.Font
	bodySize, codeSize := readingSizes(a.config.MessageFontSize, a.config.CodeFontSize)
	th.FontSize, th.CodeSize, th.InlineCodeSize = bodySize, codeSize/bodySize, 1
	th.Text, th.Muted, th.Link = colors.text, colors.muted, colors.link
	th.Strong, th.Code, th.CodeBackground = colors.strong, colors.code, colors.codeBG
	th.StrongWeight, th.LineHeight, th.CodeLineHeight = 600, readingLineHeight, readingCodeLineHeight
	th.BlockSpacing, th.ItemSpacing = 10/th.FontSize, 6/th.FontSize
	th.TableCellPadding = [2]float32{12 / th.FontSize, 8 / th.FontSize}
	th.TableBorder, th.TableHeader = colors.border, colors.panel
	th.CodeBlockBackground, th.CodeBlockBorder = colors.panel, colors.border
	syntax := &markdown.CodeColors{Text: colors.text}
	for kind, token := range colors.syntax.Tokens {
		if int(kind) < len(syntax.Tokens) {
			syntax.Tokens[kind] = markdown.TokenStyle{Color: token.Color, Bold: token.Bold, Italic: token.Italic}
		}
	}
	th.CodeColors = syntax
	th.QuoteText, th.QuoteBar, th.Rule = colors.muted, colors.border, colors.border
	for n, size := range readingHeadingScales {
		color := colors.heading
		if a.prefs.Palette == paletteCodex && a.currentPalette().dark {
			if n == 0 {
				color = s.Hex("#e5e5e5")
			} else if n >= 2 {
				color = s.Hex("#eddaa8")
			}
		}
		if n == 1 && !a.currentPalette().dark {
			color = colors.text
		}
		th.Headings[n] = markdown.HeadingStyle{Size: size, Weight: 600, Color: color, Top: 1, Bottom: 0.5}
	}

}
