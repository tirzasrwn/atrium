// Package markdown renders user-supplied Markdown to a safe HTML fragment.
// Raw HTML is shown as escaped text and dangerous URL schemes are blocked.
package markdown

import (
	"bytes"
	stdhtml "html"
	"strings"

	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/extension"
	"github.com/yuin/goldmark/renderer"
	"github.com/yuin/goldmark/util"
)

var md = goldmark.New(
	goldmark.WithExtensions(extension.GFM),
	goldmark.WithRendererOptions(
		renderer.WithNodeRenderers(util.Prioritized(safeRenderer{}, 100)),
	),
)

// Render converts body Markdown into an HTML fragment. It never emits live
// raw HTML or javascript:/vbscript:/data: URLs from the input.
func Render(body string) string {
	var buf bytes.Buffer
	if err := md.Convert([]byte(body), &buf); err != nil {
		return stdhtml.EscapeString(body)
	}
	return buf.String()
}

type safeRenderer struct{}

func (r safeRenderer) RegisterFuncs(reg renderer.NodeRendererFuncRegisterer) {
	reg.Register(ast.KindHTMLBlock, r.renderHTMLBlock)
	reg.Register(ast.KindRawHTML, r.renderRawHTML)
	reg.Register(ast.KindLink, r.renderLink)
	reg.Register(ast.KindImage, r.renderImage)
	reg.Register(ast.KindAutoLink, r.renderAutoLink)
}

func writeEscaped(w util.BufWriter, b []byte) {
	_, _ = w.Write(util.EscapeHTML(b))
}

func (r safeRenderer) renderHTMLBlock(w util.BufWriter, source []byte, node ast.Node, entering bool) (ast.WalkStatus, error) {
	n := node.(*ast.HTMLBlock)
	if entering {
		lines := n.Lines()
		for i := 0; i < lines.Len(); i++ {
			seg := lines.At(i)
			writeEscaped(w, seg.Value(source))
		}
	} else if n.HasClosure() {
		writeEscaped(w, n.ClosureLine.Value(source))
	}
	return ast.WalkContinue, nil
}

func (r safeRenderer) renderRawHTML(w util.BufWriter, source []byte, node ast.Node, entering bool) (ast.WalkStatus, error) {
	if !entering {
		return ast.WalkSkipChildren, nil
	}
	n := node.(*ast.RawHTML)
	for i := 0; i < n.Segments.Len(); i++ {
		seg := n.Segments.At(i)
		writeEscaped(w, seg.Value(source))
	}
	return ast.WalkSkipChildren, nil
}

// isSafeURL allows relative URLs and http/https/mailto links, blocking
// javascript:, vbscript:, data:, file: and any other scheme.
func isSafeURL(dest []byte) bool {
	decoded := stdhtml.UnescapeString(string(dest))
	// Browsers ignore ASCII control characters and whitespace in URLs.
	var b strings.Builder
	for _, r := range decoded {
		if r <= 0x20 || r == 0x7f {
			continue
		}
		b.WriteRune(r)
	}
	clean := strings.ToLower(b.String())
	if clean == "" {
		return true
	}
	for i := 0; i < len(clean); i++ {
		switch clean[i] {
		case ':':
			scheme := clean[:i]
			return scheme == "http" || scheme == "https" || scheme == "mailto"
		case '/', '?', '#':
			return true
		}
	}
	return true
}

func (r safeRenderer) renderLink(w util.BufWriter, source []byte, node ast.Node, entering bool) (ast.WalkStatus, error) {
	n := node.(*ast.Link)
	safe := isSafeURL(n.Destination)
	if entering {
		if !safe {
			_, _ = w.WriteString("<span>")
			return ast.WalkContinue, nil
		}
		_, _ = w.WriteString(`<a href="`)
		dest := util.URLEscape(n.Destination, true)
		_, _ = w.Write(util.EscapeHTML(dest))
		_ = w.WriteByte('"')
		if n.Title != nil {
			_, _ = w.WriteString(` title="`)
			_, _ = w.Write(util.EscapeHTML(n.Title))
			_ = w.WriteByte('"')
		}
		_, _ = w.WriteString(` rel="noopener noreferrer">`)
		return ast.WalkContinue, nil
	}
	if !safe {
		_, _ = w.WriteString("</span>")
		return ast.WalkContinue, nil
	}
	_, _ = w.WriteString("</a>")
	return ast.WalkContinue, nil
}

func (r safeRenderer) renderImage(w util.BufWriter, source []byte, node ast.Node, entering bool) (ast.WalkStatus, error) {
	if !entering {
		return ast.WalkContinue, nil
	}
	n := node.(*ast.Image)
	safe := isSafeURL(n.Destination)
	if !safe {
		writeEscaped(w, plainText(source, n))
		return ast.WalkSkipChildren, nil
	}
	_, _ = w.WriteString(`<img src="`)
	dest := util.URLEscape(n.Destination, true)
	_, _ = w.Write(util.EscapeHTML(dest))
	_, _ = w.WriteString(`" alt="`)
	writeEscaped(w, plainText(source, n))
	_ = w.WriteByte('"')
	if n.Title != nil {
		_, _ = w.WriteString(` title="`)
		_, _ = w.Write(util.EscapeHTML(n.Title))
		_ = w.WriteByte('"')
	}
	_ = w.WriteByte('>')
	return ast.WalkSkipChildren, nil
}

func (r safeRenderer) renderAutoLink(w util.BufWriter, source []byte, node ast.Node, entering bool) (ast.WalkStatus, error) {
	if !entering {
		return ast.WalkContinue, nil
	}
	n := node.(*ast.AutoLink)
	rawURL := n.URL(source)
	dest := util.URLEscape(rawURL, false)
	isEmail := n.AutoLinkType == ast.AutoLinkEmail && !bytes.HasPrefix(bytes.ToLower(dest), []byte("mailto:"))
	if isEmail {
		dest = append([]byte("mailto:"), dest...)
	}
	label := n.Label(source)
	if !isSafeURL(dest) {
		writeEscaped(w, label)
		return ast.WalkContinue, nil
	}
	_, _ = w.WriteString(`<a href="`)
	_, _ = w.Write(util.EscapeHTML(dest))
	_, _ = w.WriteString(`" rel="noopener noreferrer">`)
	writeEscaped(w, label)
	_, _ = w.WriteString("</a>")
	return ast.WalkContinue, nil
}

func plainText(source []byte, n ast.Node) []byte {
	var out []byte
	for c := n.FirstChild(); c != nil; c = c.NextSibling() {
		if t, ok := c.(*ast.Text); ok {
			out = append(out, t.Segment.Value(source)...)
		} else {
			out = append(out, plainText(source, c)...)
		}
	}
	return out
}
