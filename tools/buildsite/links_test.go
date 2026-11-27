package main

import (
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

var (
	mdLinkRe   = regexp.MustCompile(`\]\(([^)\s]+)\)`)
	codeSpanRe = regexp.MustCompile("`[^`]*`")
)

// repoMarkdown returns every markdown file in the repository, keyed by
// slash-separated path relative to the root.
func repoMarkdown(t *testing.T, root string) map[string]string {
	t.Helper()
	docs := map[string]string{}
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if p != root && (strings.HasPrefix(d.Name(), ".") || d.Name() == "site" || d.Name() == "_site") {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(p, ".md") {
			return nil
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, p)
		if err != nil {
			return err
		}
		docs[filepath.ToSlash(rel)] = string(b)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return docs
}

// proseLines blanks out fenced code so links and tables inside examples
// are not checked.
func proseLines(src string) (lines []string, unclosed bool) {
	fenced := false
	for _, l := range strings.Split(src, "\n") {
		if strings.HasPrefix(strings.TrimSpace(l), "```") {
			fenced = !fenced
			lines = append(lines, "")
			continue
		}
		if fenced {
			l = ""
		}
		lines = append(lines, l)
	}
	return lines, fenced
}

// TestMarkdownLinksAndAnchorsResolve checks every relative link in the
// repository: the file must exist and a fragment must name a heading,
// using the anchors github.com generates.
func TestMarkdownLinksAndAnchorsResolve(t *testing.T) {
	const root = "../.."
	docs := repoMarkdown(t, root)
	anchors := map[string]map[string]bool{}
	for p, src := range docs {
		anchors[p] = map[string]bool{}
		for _, h := range renderMarkdown(src, nil, "").Headings {
			anchors[p][h.GitHubSlug] = true
		}
	}
	for p, src := range docs {
		lines, unclosed := proseLines(src)
		if unclosed {
			t.Errorf("%s: unclosed code fence", p)
		}
		for n, line := range lines {
			for _, m := range mdLinkRe.FindAllStringSubmatch(codeSpanRe.ReplaceAllString(line, "x"), -1) {
				url := m[1]
				if strings.Contains(url, "://") || strings.HasPrefix(url, "mailto:") {
					continue
				}
				file, frag, _ := strings.Cut(url, "#")
				target := p
				if file != "" {
					target = path.Join(path.Dir(p), file)
				}
				info, err := os.Stat(filepath.Join(root, filepath.FromSlash(target)))
				if err != nil {
					t.Errorf("%s:%d: link %q: no such file", p, n+1, url)
					continue
				}
				if info.IsDir() {
					target = path.Join(target, "README.md")
				}
				if frag != "" && anchors[target] != nil && !anchors[target][frag] {
					t.Errorf("%s:%d: link %q: no such heading", p, n+1, url)
				}
			}
		}
	}
}

// TestMarkdownTablesHaveConsistentColumns catches an unescaped "|"
// inside a cell, which github.com treats as a column break even within a
// code span.
func TestMarkdownTablesHaveConsistentColumns(t *testing.T) {
	for p, src := range repoMarkdown(t, "../..") {
		lines, _ := proseLines(src)
		width := 0
		for n, line := range lines {
			if !strings.HasPrefix(line, "|") {
				width = 0
				continue
			}
			got := strings.Count(line, "|") - strings.Count(line, `\|`)
			if width == 0 {
				width = got
			} else if got != width {
				t.Errorf("%s:%d: table row has %d columns, header has %d", p, n+1, got-1, width-1)
			}
		}
	}
}

func TestListItemsKeepMarkupThatWrapsAcrossLines(t *testing.T) {
	r := renderMarkdown("- **bold that\n  wraps** and [a\n  link](https://example.com)\n", nil, "")
	for _, want := range []string{"<strong>bold that wraps</strong>", `href="https://example.com"`} {
		if !strings.Contains(r.HTML, want) {
			t.Errorf("missing %q in:\n%s", want, r.HTML)
		}
	}
}

func TestTableCellsUnescapePipes(t *testing.T) {
	r := renderMarkdown("| a |\n|---|\n| `\\|A\\|` |\n", nil, "")
	if !strings.Contains(r.HTML, "<code>|A|</code>") {
		t.Errorf("escaped pipe not rendered:\n%s", r.HTML)
	}
}
