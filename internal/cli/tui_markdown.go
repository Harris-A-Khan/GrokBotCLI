package cli

import (
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/charmbracelet/glamour"
	glamouransi "github.com/charmbracelet/glamour/ansi"
	"github.com/charmbracelet/glamour/styles"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

func chatMarkdownRenderer(width int) *glamour.TermRenderer {
	style := styles.LightStyleConfig
	if lipgloss.HasDarkBackground() {
		style = styles.DarkStyleConfig
	}
	zero := uint(0)
	indent := uint(2)
	style.Document = glamouransi.StyleBlock{Margin: &zero}
	style.CodeBlock.Margin = &zero
	style.CodeBlock.Indent = &indent
	style.H1, style.H2, style.H3 = glamouransi.StyleBlock{}, glamouransi.StyleBlock{}, glamouransi.StyleBlock{}
	style.H4, style.H5, style.H6 = glamouransi.StyleBlock{}, glamouransi.StyleBlock{}, glamouransi.StyleBlock{}

	renderer, _ := glamour.NewTermRenderer(
		glamour.WithStyles(style),
		glamour.WithColorProfile(lipgloss.ColorProfile()),
		glamour.WithWordWrap(width),
		glamour.WithTableWrap(true),
		glamour.WithPreservedNewLines(),
	)
	return renderer
}

var markdownSGR = regexp.MustCompile(`^\x1b\[[0-9:;]*m$`)

// Markdown entities can produce control characters after the input is parsed.
// Keep the renderer's text and colors, but remove other terminal sequences.
func cleanRenderedMarkdown(input string) string {
	var output strings.Builder
	var state byte
	for len(input) > 0 {
		seq, _, consumed, nextState := ansi.DecodeSequence(input, state, nil)
		if consumed == 0 {
			break
		}
		state, input = nextState, input[consumed:]
		first, _ := utf8.DecodeRuneInString(seq)
		if !unicode.IsControl(first) || seq == "\n" || markdownSGR.MatchString(seq) {
			output.WriteString(seq)
		}
	}
	return strings.Trim(output.String(), "\n")
}
