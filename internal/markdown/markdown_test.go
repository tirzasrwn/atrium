package markdown

import (
	"strings"
	"testing"
)

func TestRenderBasic(t *testing.T) {
	got := Render("hello **world**")
	if !strings.Contains(got, "<strong>world</strong>") {
		t.Fatalf("Render basic = %q", got)
	}
	if !strings.Contains(got, "<p>") {
		t.Fatalf("Render basic missing paragraph: %q", got)
	}
	for _, tag := range []string{"<html", "<body", "<!DOCTYPE"} {
		if strings.Contains(strings.ToLower(got), tag) {
			t.Fatalf("output is not a fragment, contains %q: %q", tag, got)
		}
	}
}

func TestRenderEscapesRawHTML(t *testing.T) {
	cases := []struct {
		name    string
		input   string
		forbid  []string
		require []string
	}{
		{
			name:    "script block",
			input:   "<script>alert(1)</script>",
			forbid:  []string{"<script"},
			require: []string{"&lt;script&gt;"},
		},
		{
			name:    "img onerror",
			input:   `<img src=x onerror=alert(1)>`,
			forbid:  []string{"<img"},
			require: []string{"&lt;img"},
		},
		{
			name:    "iframe",
			input:   `<iframe src="https://evil.example"></iframe>`,
			forbid:  []string{"<iframe"},
			require: []string{"&lt;iframe"},
		},
		{
			name:    "inline html in paragraph",
			input:   `hello <b onclick="x()">bold</b>`,
			forbid:  []string{"<b", "</b>"},
			require: []string{"&lt;b", "hello"},
		},
		{
			name:    "html comment",
			input:   `<!-- <script>alert(1)</script> -->`,
			forbid:  []string{"<!--", "<script"},
			require: []string{"&lt;!--"},
		},
		{
			name:    "svg payload",
			input:   `<svg onload=alert(1)>`,
			forbid:  []string{"<svg"},
			require: []string{"&lt;svg"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := Render(tc.input)
			lower := strings.ToLower(got)
			for _, f := range tc.forbid {
				if strings.Contains(lower, strings.ToLower(f)) {
					t.Fatalf("output contains forbidden %q: %q", f, got)
				}
			}
			for _, r := range tc.require {
				if !strings.Contains(got, r) {
					t.Fatalf("output missing %q: %q", r, got)
				}
			}
		})
	}
}

func TestRenderBlocksDangerousLinks(t *testing.T) {
	cases := []struct {
		name  string
		input string
	}{
		{"javascript", `[click](javascript:alert(1))`},
		{"javascript mixed case", `[click](JaVaScRiPt:alert(1))`},
		{"vbscript", `[click](vbscript:msgbox(1))`},
		{"data html", `[click](data:text/html,<script>alert(1)</script>)`},
		{"data image link", `[click](data:image/png;base64,AAAA)`},
		{"javascript image", `![alt](javascript:alert(1))`},
		{"data image", `![alt](data:image/png;base64,AAAA)`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := strings.ToLower(Render(tc.input))
			for _, bad := range []string{"javascript:", "vbscript:", "data:"} {
				if strings.Contains(got, bad) {
					t.Fatalf("output contains dangerous scheme %q: %q", bad, got)
				}
			}
			if strings.Contains(got, "<script") {
				t.Fatalf("output contains script tag: %q", got)
			}
		})
	}
}

func TestRenderSafeLinksAndRel(t *testing.T) {
	got := Render("[Atrium](https://example.com/docs)")
	if !strings.Contains(got, `href="https://example.com/docs"`) {
		t.Fatalf("safe link missing href: %q", got)
	}
	if !strings.Contains(got, `rel="noopener noreferrer"`) {
		t.Fatalf("safe link missing rel: %q", got)
	}
	if !strings.Contains(got, "</a>") || !strings.Contains(got, "Atrium") {
		t.Fatalf("link text missing: %q", got)
	}

	got = Render("https://example.com/auto")
	if !strings.Contains(got, `href="https://example.com/auto"`) {
		t.Fatalf("autolink missing href: %q", got)
	}
	if !strings.Contains(got, `rel="noopener noreferrer"`) {
		t.Fatalf("autolink missing rel: %q", got)
	}
}

func TestRenderSafeImage(t *testing.T) {
	got := Render("![cat](https://example.com/cat.png)")
	if !strings.Contains(got, `<img src="https://example.com/cat.png"`) {
		t.Fatalf("safe image missing src: %q", got)
	}
	if !strings.Contains(got, `alt="cat"`) {
		t.Fatalf("safe image missing alt: %q", got)
	}
}

func TestRenderCodeFenceNotLiveHTML(t *testing.T) {
	got := Render("```html\n<script>alert(1)</script>\n```")
	if strings.Contains(got, "<script") {
		t.Fatalf("code fence rendered live script: %q", got)
	}
	if !strings.Contains(got, "&lt;script&gt;") {
		t.Fatalf("code fence did not escape HTML: %q", got)
	}
}
