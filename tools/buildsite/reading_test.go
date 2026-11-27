package main

import (
	"os/exec"
	"strings"
	"testing"
)

// TestManifestCategoriesAreContiguous stops a category from appearing as
// two separate sidebar groups.
func TestManifestCategoriesAreContiguous(t *testing.T) {
	seen := map[string]bool{}
	last := ""
	for _, spec := range manifest {
		if spec.Category != last && seen[spec.Category] {
			t.Errorf("category %q is split: %s is separated from its group", spec.Category, spec.Path)
		}
		seen[spec.Category] = true
		last = spec.Category
	}
}

// TestEveryMarkdownGuideIsPublished catches a new document that was never
// added to the manifest. Focused deep dives must not silently go missing.
func TestEveryMarkdownGuideIsPublished(t *testing.T) {
	listed := map[string]bool{}
	for _, spec := range manifest {
		listed[spec.Path] = true
	}
	for p := range repoMarkdown(t, "../..") {
		if !listed[p] {
			t.Errorf("%s is not in the site manifest", p)
		}
	}
}

func TestPagerAndReadingTime(t *testing.T) {
	page, err := buildSite("../..", fixTime)
	if err != nil {
		t.Fatal(err)
	}
	body := pageBody(page)
	if got := strings.Count(body, `class="doc-pager"`); got != len(manifest) {
		t.Errorf("got %d pagers, want %d", got, len(manifest))
	}
	for class, want := range map[string]int{"pager-prev": len(manifest) - 1, "pager-next": len(manifest) - 1} {
		if got := strings.Count(body, `class="pager-link `+class+`"`); got != want {
			t.Errorf("got %d %s links, want %d", got, class, want)
		}
	}
	if got := strings.Count(body, `class="doc-time"`); got != len(manifest) {
		t.Errorf("got %d reading times, want %d", got, len(manifest))
	}
	for _, id := range []string{"palette-list", "palette-count", "nav-filter", "font-up", "focus-toggle", "toc-toggle", "to-top", "hero-resume"} {
		if !strings.Contains(body, `id="`+id+`"`) {
			t.Errorf("page element #%s missing", id)
		}
	}
}

func TestReadingMinutesIgnoresCode(t *testing.T) {
	src := strings.Repeat("word ", 400) + "\n```\n" + strings.Repeat("code ", 4000) + "\n```\n"
	if got := readingMinutes(src); got != 2 {
		t.Errorf("readingMinutes = %d, want 2", got)
	}
}

func TestImageSyntaxDoesNotLeaveAStrayBang(t *testing.T) {
	r := renderMarkdown("[![badge](https://example.com/a.svg)](https://example.com) Stop!\n", nil, "")
	want := `<a href="https://example.com" target="_blank" rel="noopener">badge</a> Stop!`
	if !strings.Contains(r.HTML, want) {
		t.Errorf("unexpected rendering:\n%s", r.HTML)
	}
}

// TestSearchBehaviour runs the Node tests for the browser search engine.
func TestSearchBehaviour(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node is not installed")
	}
	if out, err := exec.Command(node, "search_test.mjs").CombinedOutput(); err != nil {
		t.Fatalf("search_test.mjs: %v\n%s", err, out)
	}
}
