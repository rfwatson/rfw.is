package generator_test

import (
	"embed"
	"fmt"
	"io"
	"io/fs"
	"testing"
	"time"

	"github.com/rfwatson/rfw.is/internal/generator"
	"github.com/rfwatson/rfw.is/internal/markdown"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

//go:embed testdata/site-single-blog-post
var siteSingleBlogPost embed.FS

func TestGenerator(t *testing.T) {
	assertOpenGraphTags := func(t *testing.T, content string, title, description, image, imageAlt string) {
		assert.Contains(t, content, `<meta property="og:type" content="article">`)

		if title != "" {
			assert.Contains(t, content, fmt.Sprintf(`<meta property="og:title" content="%s">`, title))
		}

		if description != "" {
			assert.Contains(t, content, fmt.Sprintf(`<meta property="og:description" content="%s">`, description))
		}

		if image != "" {
			assert.Contains(t, content, fmt.Sprintf(`<meta property="og:image" content="%s">`, image))
		}

		if imageAlt != "" {
			assert.Contains(t, content, fmt.Sprintf(`<meta property="og:image:alt" content="%s">`, imageAlt))
		}
	}

	testCases := []struct {
		name     string
		fs       fs.FS
		wantSite map[string]func(*testing.T, string, markdown.FrontMatter)
		wantErr  string
	}{
		{
			name: "single blog post",
			fs:   mustBuildSubFS(t, siteSingleBlogPost, "testdata/site-single-blog-post"),
			wantSite: map[string]func(*testing.T, string, markdown.FrontMatter){
				"index.html": func(t *testing.T, content string, fm markdown.FrontMatter) {
					assert.Equal(t, "Blog", fm.Title)

					assertOpenGraphTags(t, content, "Blog | rfw.is", "My blog", "", "")

					assert.Contains(t, content, "<html>")
					assert.Contains(t, content, "<title>Blog | rfw.is</title>")

					assert.Contains(t, content, "Hello world")
					assert.Contains(t, content, "/2026-01-01-hello-world.html")
					assert.NotContains(t, content, "Published")
				},
				"blog/2026-01-01-hello-world.html": func(t *testing.T, content string, fm markdown.FrontMatter) {
					assert.Equal(t, "Hello world", fm.Title)
					assert.Equal(t, time.Date(2026, 1, 1, 10, 0, 0, 0, time.UTC), fm.PublishedAt)

					assertOpenGraphTags(t, content, "Hello world | rfw.is", "Saying hello to the world.", "https://rfw.is/image.png", "Some alt text.")

					assert.Contains(t, content, "<html>")
					assert.Contains(t, content, "<title>Hello world | rfw.is</title>")
					assert.Contains(t, content, "Published 2026-01-01")
				},
				"about.html": func(t *testing.T, content string, fm markdown.FrontMatter) {
					assert.Equal(t, "About me", fm.Title)
					assert.Equal(t, time.Date(2026, 9, 12, 10, 0, 0, 0, time.UTC), fm.PublishedAt)

					assert.Contains(t, content, "<html>")
					assert.Contains(t, content, "<title>About me | rfw.is</title>")
					assert.Contains(t, content, "Hello, world")
					assert.NotContains(t, content, "Published")
				},
				"main.css": func(t *testing.T, content string, _ markdown.FrontMatter) {
					assert.Contains(t, content, "background-color: #ffffff")
				},
			},
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			g, err := generator.New(tc.fs, "http://localhost:8000")
			require.NoError(t, err)

			site, err := g.Generate(t.Context())
			if tc.wantErr != "" {
				require.EqualError(t, err, tc.wantErr)
			} else {
				require.NoError(t, err)

				require.Len(t, site, len(tc.wantSite), "expected %d docs but got %d", len(tc.wantSite), len(site))

				for path, doc := range site {
					assertFunc, ok := tc.wantSite[path]
					require.Truef(t, ok, "no matching assert function for path %q", path)

					bytes, err := io.ReadAll(doc.Content)
					require.NoError(t, err)

					assertFunc(t, string(bytes), doc.FrontMatter)
				}
			}
		})
	}
}

func mustBuildSubFS(t *testing.T, files fs.FS, path string) fs.FS {
	t.Helper()

	subFS, err := fs.Sub(files, path)
	require.NoError(t, err)

	return subFS
}
