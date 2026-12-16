// Package epub writes a small EPUB 3 book (with an EPUB 2 table of contents
// too, for older e-readers): one chapter per section of a paper, so it can
// be read on a Kobo, a Kindle (through Send to Kindle) or any e-book app.
package epub

import (
	"archive/zip"
	"bytes"
	"fmt"
	"html"
	"strings"
	"time"
)

// Chapter is one section. Body is XHTML made with Escape: it goes into the
// book as it is.
type Chapter struct {
	Title string
	Body  string
	// File is the chapter's file name without ".xhtml", for links between
	// chapters; "" means c1, c2… by position. Use letters, digits and dashes.
	File string
	// Parts are places inside the chapter listed under it in the table of
	// contents.
	Parts []Part
}

// Part is a place in a chapter: Anchor is the id of an element in its Body.
type Part struct {
	Title  string
	Anchor string
}

func (b Book) file(i int) string {
	if f := b.Chapters[i].File; f != "" {
		return f + ".xhtml"
	}
	return fmt.Sprintf("c%d.xhtml", i+1)
}

// Book is the paper.
type Book struct {
	ID       string // stable per edition, e.g. "urn:morning-edition:<user>:<date>"
	Title    string
	Author   string
	Date     time.Time
	Chapters []Chapter
	// Cover is a JPEG for the book's cover, or nil for none. It is the
	// library's picture of the book and its first page.
	Cover []byte
}

// Escape makes text safe inside XHTML.
func Escape(s string) string { return html.EscapeString(s) }

const css = `body { font-family: serif; line-height: 1.45; margin: 0 4%; }
h1 { font-size: 1.5em; margin: .6em 0 .2em; } h2 { font-size: 1.15em; margin: 1.1em 0 .1em; }
p { margin: .3em 0; } .by { font-size: .85em; color: #444; margin: 0 0 .3em; } .intro { font-style: italic; }
.when { font-weight: bold; } ul { padding-left: 1.1em; } li { margin: .35em 0; }
hr { border: 0; border-top: 1px solid #888; margin: 1em 0; }`

// Write returns the book as an .epub file.
func (b Book) Write() ([]byte, error) {
	var buf bytes.Buffer
	z := zip.NewWriter(&buf)
	// The mimetype entry comes first and uncompressed, as readers expect.
	w, err := z.CreateHeader(&zip.FileHeader{Name: "mimetype", Method: zip.Store})
	if err != nil {
		return nil, err
	}
	w.Write([]byte("application/epub+zip"))
	files := []struct{ name, body string }{
		{"META-INF/container.xml", `<?xml version="1.0" encoding="UTF-8"?>
<container version="1.0" xmlns="urn:oasis:names:tc:opendocument:xmlns:container">
<rootfiles><rootfile full-path="OEBPS/content.opf" media-type="application/oebps-package+xml"/></rootfiles>
</container>`},
		{"OEBPS/style.css", css},
		{"OEBPS/content.opf", b.opf()},
		{"OEBPS/nav.xhtml", b.nav()},
		{"OEBPS/toc.ncx", b.ncx()},
	}
	for i, c := range b.Chapters {
		files = append(files, struct{ name, body string }{"OEBPS/" + b.file(i), page(c.Title, c.Body)})
	}
	if b.Cover != nil {
		files = append(files, struct{ name, body string }{"OEBPS/cover.xhtml", `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE html>
<html xmlns="http://www.w3.org/1999/xhtml" xmlns:epub="http://www.idpf.org/2007/ops" lang="en" xml:lang="en">
<head><meta charset="UTF-8"/><title>Cover</title>
<style type="text/css">body { margin: 0; padding: 0; text-align: center; } img { max-width: 100%; max-height: 100%; }</style></head>
<body epub:type="cover"><img src="cover.jpg" alt="` + Escape(b.Title) + `"/></body></html>`},
			struct{ name, body string }{"OEBPS/cover.jpg", string(b.Cover)})
	}
	for _, f := range files {
		w, err := z.Create(f.name)
		if err != nil {
			return nil, err
		}
		if _, err := w.Write([]byte(f.body)); err != nil {
			return nil, err
		}
	}
	if err := z.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func page(title, body string) string {
	return `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE html>
<html xmlns="http://www.w3.org/1999/xhtml" xmlns:epub="http://www.idpf.org/2007/ops" lang="en" xml:lang="en">
<head><meta charset="UTF-8"/><title>` + Escape(title) + `</title><link rel="stylesheet" type="text/css" href="style.css"/></head>
<body><h1>` + Escape(title) + `</h1>
` + body + `
</body></html>`
}

func (b Book) opf() string {
	var man, spine, meta, guide strings.Builder
	if b.Cover != nil {
		// cover-image for EPUB 3; the meta and the guide for EPUB 2 readers.
		man.WriteString(`<item id="cover-image" href="cover.jpg" media-type="image/jpeg" properties="cover-image"/>` + "\n")
		man.WriteString(`<item id="cover" href="cover.xhtml" media-type="application/xhtml+xml"/>` + "\n")
		spine.WriteString(`<itemref idref="cover"/>` + "\n")
		meta.WriteString(`<meta name="cover" content="cover-image"/>` + "\n")
		guide.WriteString(`<guide><reference type="cover" title="Cover" href="cover.xhtml"/></guide>` + "\n")
	}
	for i := range b.Chapters {
		fmt.Fprintf(&man, `<item id="c%d" href="%s" media-type="application/xhtml+xml"/>`+"\n", i+1, b.file(i))
		fmt.Fprintf(&spine, `<itemref idref="c%d"/>`+"\n", i+1)
	}
	return `<?xml version="1.0" encoding="UTF-8"?>
<package xmlns="http://www.idpf.org/2007/opf" version="3.0" unique-identifier="bookid" xml:lang="en">
<metadata xmlns:dc="http://purl.org/dc/elements/1.1/">
<dc:identifier id="bookid">` + Escape(b.ID) + `</dc:identifier>
<dc:title>` + Escape(b.Title) + `</dc:title>
<dc:creator>` + Escape(b.Author) + `</dc:creator>
<dc:language>en</dc:language>
<dc:date>` + b.Date.Format("2006-01-02") + `</dc:date>
<meta property="dcterms:modified">` + time.Now().UTC().Format("2006-01-02T15:04:05Z") + `</meta>
` + meta.String() + `</metadata>
<manifest>
<item id="nav" href="nav.xhtml" media-type="application/xhtml+xml" properties="nav"/>
<item id="ncx" href="toc.ncx" media-type="application/x-dtbncx+xml"/>
<item id="css" href="style.css" media-type="text/css"/>
` + man.String() + `</manifest>
<spine toc="ncx">
` + spine.String() + `</spine>
` + guide.String() + `</package>`
}

func (b Book) nav() string {
	var li strings.Builder
	for i, c := range b.Chapters {
		fmt.Fprintf(&li, `<li><a href="%s">%s</a>`, b.file(i), Escape(c.Title))
		if len(c.Parts) > 0 {
			li.WriteString("<ol>\n")
			for _, p := range c.Parts {
				fmt.Fprintf(&li, `<li><a href="%s#%s">%s</a></li>`+"\n", b.file(i), Escape(p.Anchor), Escape(p.Title))
			}
			li.WriteString("</ol>")
		}
		li.WriteString("</li>\n")
	}
	return `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE html>
<html xmlns="http://www.w3.org/1999/xhtml" xmlns:epub="http://www.idpf.org/2007/ops" lang="en" xml:lang="en">
<head><meta charset="UTF-8"/><title>Contents</title></head>
<body><nav epub:type="toc"><h1>Contents</h1><ol>
` + li.String() + `</ol></nav></body></html>`
}

func (b Book) ncx() string {
	var pts strings.Builder
	order := 0
	for i, c := range b.Chapters {
		order++
		fmt.Fprintf(&pts, `<navPoint id="p%d" playOrder="%d"><navLabel><text>%s</text></navLabel><content src="%s"/>`,
			order, order, Escape(c.Title), b.file(i))
		for _, p := range c.Parts {
			order++
			fmt.Fprintf(&pts, "\n"+`<navPoint id="p%d" playOrder="%d"><navLabel><text>%s</text></navLabel><content src="%s#%s"/></navPoint>`,
				order, order, Escape(p.Title), b.file(i), Escape(p.Anchor))
		}
		pts.WriteString("</navPoint>\n")
	}
	return `<?xml version="1.0" encoding="UTF-8"?>
<ncx xmlns="http://www.daisy.org/z3986/2005/ncx/" version="2005-1">
<head><meta name="dtb:uid" content="` + Escape(b.ID) + `"/></head>
<docTitle><text>` + Escape(b.Title) + `</text></docTitle>
<navMap>
` + pts.String() + `</navMap>
</ncx>`
}
