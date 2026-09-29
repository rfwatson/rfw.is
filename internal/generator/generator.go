// Package generator handles static site generation.
package generator

import (
	"bytes"
	"cmp"
	"context"
	"fmt"
	"html/template"
	"io"
	"io/fs"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	"github.com/rfwatson/rfw.is/internal/markdown"
)

// Generator generates a static site.
type Generator struct {
	fs      fs.FS
	tmpl    *template.Template
	baseURL string
}

// A Site is a collection of documents.
type Site map[string]Document

// A Document is a piece of content written to a single file in the generated
// site - for example, a single HTML or CSS file.
type Document struct {
	Content     io.Reader            // Content is the content of the document.
	Path        string               // Path is the path to which the document should be written.
	FrontMatter markdown.FrontMatter // FrontMatter is any front matter which was associated with the source file.
}

// New returns a new [*Generator].
func New(f fs.FS, baseURL string) (*Generator, error) {
	tmpl, err := template.New("").ParseFS(f, "layouts/*.html.tmpl")
	if err != nil {
		return nil, fmt.Errorf("parse template: %w", err)
	}

	return &Generator{fs: f, tmpl: tmpl, baseURL: baseURL}, nil
}

// Generate generates the static site.
func (g *Generator) Generate(ctx context.Context) (Site, error) {
	site := make(Site)

	// Blog posts
	blogPosts, err := g.generateBlogPosts()
	if err != nil {
		return nil, fmt.Errorf("generate blog posts: %w", err)
	}
	for _, resource := range blogPosts {
		site[resource.Path] = resource
	}

	// Blog index
	index, err := g.generateBlogIndex(blogPosts)
	if err != nil {
		return nil, fmt.Errorf("generate index: %w", err)
	}
	site["index.html"] = index

	// Pages
	pages, err := g.generatePages()
	if err != nil {
		return nil, fmt.Errorf("generate pages: %w", err)
	}
	for _, resource := range pages {
		site[resource.Path] = resource
	}

	// CSS
	cssDocs, err := g.generateCSS(ctx)
	if err != nil {
		return nil, fmt.Errorf("generate CSS: %w", err)
	}
	for _, doc := range cssDocs {
		site[doc.Path] = doc
	}

	// Images (later, extend to other static files)
	imageDocs, err := g.copyImages(ctx)
	if err != nil {
		return nil, fmt.Errorf("copy images: %w", err)
	}
	for _, doc := range imageDocs {
		site[doc.Path] = doc
	}

	return site, nil
}

func (g *Generator) generateBlogPosts() ([]Document, error) {
	var blogPosts []Document

	if err := fs.WalkDir(g.fs, ".", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}

		if d.IsDir() {
			return nil
		}

		if !strings.HasPrefix(path, "blog/") {
			return nil
		}

		if strings.HasSuffix(path, "index.md") {
			return nil
		}

		if !strings.HasSuffix(path, ".md") {
			return nil
		}

		doc, err := g.generateHTML(path, "post.html.tmpl", nil)
		if err != nil {
			return err
		}

		blogPosts = append(blogPosts, doc)

		return nil
	}); err != nil {
		return nil, fmt.Errorf("walk dir: %w", err)
	}

	return blogPosts, nil
}

func (g *Generator) generatePages() ([]Document, error) {
	var pages []Document

	if err := fs.WalkDir(g.fs, ".", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}

		if d.IsDir() {
			return nil
		}

		// NOTE: for now, pages must be at root level of the content folder.
		if strings.Contains(path, "/") {
			return nil
		}

		if !strings.HasSuffix(path, ".md") {
			return nil
		}

		doc, err := g.generateHTML(path, "page.html.tmpl", nil)
		if err != nil {
			return err
		}

		pages = append(pages, doc)

		return nil
	}); err != nil {
		return nil, fmt.Errorf("walk dir: %w", err)
	}

	return pages, nil
}

func (g *Generator) generateBlogIndex(blogPosts []Document) (Document, error) {
	blogPosts = slices.Clone(blogPosts)
	slices.SortFunc(blogPosts, func(a, b Document) int {
		return cmp.Compare(-a.FrontMatter.PublishedAt.Unix(), -b.FrontMatter.PublishedAt.Unix())
	})

	type listPost struct {
		Title       string
		PublishedAt string
		Path        string
	}

	listPosts := make([]listPost, len(blogPosts))
	for i, post := range blogPosts {
		listPosts[i] = listPost{
			Title:       post.FrontMatter.Title,
			PublishedAt: post.FrontMatter.PublishedAt.Format(dateFormatDateOnly),
			Path:        "/" + post.Path,
		}
	}

	doc, err := g.generateHTML("blog/index.md", "index.html.tmpl", map[string]any{"Posts": listPosts})
	if err != nil {
		return Document{}, err
	}

	return doc, nil
}

const dateFormatDateOnly = "2006-01-02"

// generateHTML generates a full HTML document from the provided
// markdown source in a series of transformations:
//
//  1. render markdown to HTML
//  2. wrap with html/template template and metadata tags, based on markdown and
//     front mattercontent
//  3. render the generated HTML inside a layout
func (g *Generator) generateHTML(md string, layoutName string, data map[string]any) (Document, error) {
	f, err := g.fs.Open(md)
	if err != nil {
		return Document{}, fmt.Errorf("open markdown: %w", err)
	}
	defer f.Close() //nolint:errcheck

	var html bytes.Buffer
	var fm markdown.FrontMatter
	if err = markdown.Parse(&html, &fm, f); err != nil {
		return Document{}, fmt.Errorf("parse markdown: %w", err)
	}

	htmlPath := buildHTMLPath(md)

	if data == nil {
		data = make(map[string]any)
	}

	// We could just pass the entire front matter struct to templates, and avoid
	// wiring in each field manually.
	data["Title"] = fm.Title
	data["Description"] = fm.Description
	data["Image"] = fm.Image
	data["ImageAlt"] = fm.ImageAlt
	data["PageTitle"] = pageTitle(fm.Title)
	data["PublishedAt"] = fm.PublishedAt.Format(dateFormatDateOnly)
	data["Path"] = "/" + htmlPath
	data["URL"] = fmt.Sprintf("%s%s", g.baseURL, data["Path"])
	data["Content"] = template.HTML(html.String())

	tmpl, err := g.tmpl.Clone()
	if err != nil {
		return Document{}, fmt.Errorf("clone template: %w", err)
	}

	// layout is a dynamically created template which does nothing except execute
	// another template matching the provided layoutName. In other words, it
	// dynamically switches layout for this single cloned template set.
	layout := fmt.Sprintf(`{{template "%s" .}}`, layoutName)
	if tmpl, err = tmpl.New("layout").Parse(layout); err != nil {
		return Document{}, fmt.Errorf("parse layout: %w", err)
	}

	var docHTML bytes.Buffer
	if err := tmpl.ExecuteTemplate(&docHTML, "main.html.tmpl", data); err != nil {
		return Document{}, fmt.Errorf("execute template: %w", err)
	}

	return Document{
		Content:     &docHTML,
		Path:        htmlPath,
		FrontMatter: fm,
	}, nil
}

func (g *Generator) generateCSS(ctx context.Context) ([]Document, error) {
	var docs []Document

	if err := fs.WalkDir(g.fs, ".", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}

		if d.IsDir() {
			return nil
		}

		if !strings.Contains(path, "static/") {
			return nil
		}

		if !strings.HasSuffix(path, ".scss") {
			return nil
		}

		f, err := g.fs.Open(path)
		if err != nil {
			return fmt.Errorf("open scss file: %w", err)
		}
		defer f.Close() //nolint:errcheck

		var stdout, stderr bytes.Buffer
		cmd := exec.CommandContext(ctx, "sass", "--stdin")
		cmd.Stdin = f
		cmd.Stdout = &stdout
		cmd.Stderr = &stderr

		if err := cmd.Run(); err != nil {
			return fmt.Errorf("run sass: %w (stderr: %s)", err, stderr.String())
		}

		outPath := strings.Replace(filepath.Base(path), ".scss", ".css", 1)
		docs = append(docs, Document{Content: &stdout, Path: outPath})

		return nil
	}); err != nil {
		return nil, fmt.Errorf("walk dir: %w", err)
	}

	return docs, nil
}

func (g *Generator) copyImages(context.Context) ([]Document, error) {
	var docs []Document

	if err := fs.WalkDir(g.fs, ".", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}

		if d.IsDir() {
			return nil
		}

		if !strings.Contains(path, "static/images/") {
			return nil
		}

		f, err := g.fs.Open(path)
		if err != nil {
			return fmt.Errorf("open scss file: %w", err)
		}
		defer f.Close() //nolint:errcheck

		// For now, just reading the image into memory is fine.
		// We could avoid this by making Content an io.ReadCloser instead, and make
		// the caller responsible for closing it.
		imageBytes, err := io.ReadAll(f)
		if err != nil {
			return fmt.Errorf("read image: %w", err)
		}

		outPath := filepath.Join("images", filepath.Base(path))
		docs = append(docs, Document{Content: bytes.NewReader(imageBytes), Path: outPath})

		return nil
	}); err != nil {
		return nil, fmt.Errorf("walk dir: %w", err)
	}

	return docs, nil
}
