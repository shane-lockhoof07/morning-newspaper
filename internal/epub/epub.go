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
}

// Book is the paper.
type Book struct {
	ID       string // stable per edition, e.g. "urn:morning-edition:<user>:<date>"
	Title    string
	Author   string
	Date     time.Time
	Chapters []Chapter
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
		files = append(files, struct{ name, body string }{fmt.Sprintf("OEBPS/c%d.xhtml", i+1), page(c.Title, c.Body)})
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
	var man, spine strings.Builder
	for i := range b.Chapters {
		fmt.Fprintf(&man, `<item id="c%d" href="c%d.xhtml" media-type="application/xhtml+xml"/>`+"\n", i+1, i+1)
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
</metadata>
<manifest>
<item id="nav" href="nav.xhtml" media-type="application/xhtml+xml" properties="nav"/>
<item id="ncx" href="toc.ncx" media-type="application/x-dtbncx+xml"/>
<item id="css" href="style.css" media-type="text/css"/>
` + man.String() + `</manifest>
<spine toc="ncx">
` + spine.String() + `</spine>
</package>`
}

func (b Book) nav() string {
	var li strings.Builder
	for i, c := range b.Chapters {
		fmt.Fprintf(&li, `<li><a href="c%d.xhtml">%s</a></li>`+"\n", i+1, Escape(c.Title))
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
	for i, c := range b.Chapters {
		fmt.Fprintf(&pts, `<navPoint id="p%d" playOrder="%d"><navLabel><text>%s</text></navLabel><content src="c%d.xhtml"/></navPoint>`+"\n",
			i+1, i+1, Escape(c.Title), i+1)
	}
	return `<?xml version="1.0" encoding="UTF-8"?>
<ncx xmlns="http://www.daisy.org/z3986/2005/ncx/" version="2005-1">
<head><meta name="dtb:uid" content="` + Escape(b.ID) + `"/></head>
<docTitle><text>` + Escape(b.Title) + `</text></docTitle>
<navMap>
` + pts.String() + `</navMap>
</ncx>`
}
