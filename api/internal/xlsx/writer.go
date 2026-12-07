package xlsx

import (
	"archive/zip"
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"math"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// OutSheet is one worksheet for Write.
type OutSheet struct {
	Name   string
	Hidden bool
	// Rows holds cell values: string, float64, int, bool or nil (empty cell).
	// A string is always written as text, never as a formula, so text taken
	// from stored data cannot run when the file is opened.
	Rows     [][]any
	Comments []OutComment
}

// OutComment is a comment anchored to a cell. By default it is written as a
// threaded comment (plus the legacy mirror Excel writes alongside it).
// Replies are written as threaded replies to this comment.
type OutComment struct {
	Ref    string
	Author string
	Text   string
	At     time.Time
	// LegacyOnly writes only a classic comments part entry (no threaded
	// comment, no person). Replies are ignored for legacy-only comments.
	LegacyOnly bool
	Replies    []OutComment
}

// MaxSheetNameRunes is the longest sheet name Excel accepts.
const MaxSheetNameRunes = 31

const (
	nsMain = "http://schemas.openxmlformats.org/spreadsheetml/2006/main"
	nsRel  = "http://schemas.openxmlformats.org/officeDocument/2006/relationships"
	nsPkg  = "http://schemas.openxmlformats.org/package/2006/relationships"
	nsTC   = "http://schemas.microsoft.com/office/spreadsheetml/2018/threadedcomments"
	relTC  = "http://schemas.microsoft.com/office/2017/10/relationships/threadedComment"
	relPer = "http://schemas.microsoft.com/office/2017/10/relationships/person"
	relCmt = nsRel + "/comments"
)

// Write writes a minimal valid .xlsx package holding sheets to w. It
// refuses a sheet name Excel would refuse (empty, longer than
// MaxSheetNameRunes, containing any of []:*?/\, or repeated ignoring case),
// a number that is NaN or infinite, and a cell value of any other type.
func Write(w io.Writer, sheets []OutSheet) error {
	if err := checkSheetNames(sheets); err != nil {
		return err
	}
	parts := newParts()

	// Shared strings, de-duplicated in first-use order.
	var sst []string
	sstIdx := map[string]int{}
	intern := func(s string) int {
		if i, ok := sstIdx[s]; ok {
			return i
		}
		sstIdx[s] = len(sst)
		sst = append(sst, s)
		return len(sst) - 1
	}

	persons := map[string]string{} // author -> person id
	var personOrder []string
	personID := func(author string) string {
		if id, ok := persons[author]; ok {
			return id
		}
		id := fmt.Sprintf("{00000000-0000-0000-0000-%012d}", len(persons)+1)
		persons[author] = id
		personOrder = append(personOrder, author)
		return id
	}

	ct := &strings.Builder{}
	ct.WriteString(`<?xml version="1.0" encoding="UTF-8" standalone="yes"?>` +
		`<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types">` +
		`<Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/>` +
		`<Default Extension="xml" ContentType="application/xml"/>` +
		`<Override PartName="/xl/workbook.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.sheet.main+xml"/>` +
		`<Override PartName="/xl/sharedStrings.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.sharedStrings+xml"/>`)

	wb := &strings.Builder{}
	wb.WriteString(`<?xml version="1.0" encoding="UTF-8" standalone="yes"?>` +
		`<workbook xmlns="` + nsMain + `" xmlns:r="` + nsRel + `"><sheets>`)
	wbRels := &strings.Builder{}
	wbRels.WriteString(`<?xml version="1.0" encoding="UTF-8" standalone="yes"?>` +
		`<Relationships xmlns="` + nsPkg + `">`)

	threadedN, legacyN := 0, 0
	for i, sh := range sheets {
		n := i + 1
		state := ""
		if sh.Hidden {
			state = ` state="hidden"`
		}
		fmt.Fprintf(wb, `<sheet name="%s" sheetId="%d"%s r:id="rId%d"/>`, esc(sh.Name), n, state, n)
		fmt.Fprintf(wbRels, `<Relationship Id="rId%d" Type="%s/worksheet" Target="worksheets/sheet%d.xml"/>`, n, nsRel, n)
		fmt.Fprintf(ct, `<Override PartName="/xl/worksheets/sheet%d.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.worksheet+xml"/>`, n)

		sx := &strings.Builder{}
		sx.WriteString(`<?xml version="1.0" encoding="UTF-8" standalone="yes"?>` +
			`<worksheet xmlns="` + nsMain + `"><sheetData>`)
		for ri, row := range sh.Rows {
			fmt.Fprintf(sx, `<row r="%d">`, ri+1)
			for ci, v := range row {
				ref := colName(ci+1) + strconv.Itoa(ri+1)
				switch x := v.(type) {
				case nil:
				case string:
					fmt.Fprintf(sx, `<c r="%s" t="s"><v>%d</v></c>`, ref, intern(x))
				case float64:
					if math.IsNaN(x) || math.IsInf(x, 0) {
						return fmt.Errorf("xlsx: sheet %q cell %s: %v is not a finite number", sh.Name, ref, x)
					}
					fmt.Fprintf(sx, `<c r="%s"><v>%s</v></c>`, ref, strconv.FormatFloat(x, 'g', -1, 64))
				case int:
					fmt.Fprintf(sx, `<c r="%s"><v>%d</v></c>`, ref, x)
				case bool:
					b := 0
					if x {
						b = 1
					}
					fmt.Fprintf(sx, `<c r="%s" t="b"><v>%d</v></c>`, ref, b)
				default:
					return fmt.Errorf("xlsx: sheet %q cell %s: unsupported cell type %T", sh.Name, ref, v)
				}
			}
			sx.WriteString(`</row>`)
		}
		sx.WriteString(`</sheetData></worksheet>`)
		parts.add(fmt.Sprintf("xl/worksheets/sheet%d.xml", n), sx.String())

		if len(sh.Comments) == 0 {
			continue
		}
		var threaded, legacy []outComment
		for _, c := range sh.Comments {
			if c.LegacyOnly {
				legacy = append(legacy, outComment{c: c})
				continue
			}
			threadedN++
			id := fmt.Sprintf("{10000000-0000-0000-0000-%012d}", threadedN)
			threaded = append(threaded, outComment{c: c, id: id})
			legacy = append(legacy, outComment{c: c, mirror: true})
			for _, r := range c.Replies {
				threadedN++
				rid := fmt.Sprintf("{10000000-0000-0000-0000-%012d}", threadedN)
				r.Ref = c.Ref
				threaded = append(threaded, outComment{c: r, id: rid, parent: id})
			}
		}
		rels := &strings.Builder{}
		rels.WriteString(`<?xml version="1.0" encoding="UTF-8" standalone="yes"?>` +
			`<Relationships xmlns="` + nsPkg + `">`)
		if len(legacy) > 0 {
			legacyN++
			name := fmt.Sprintf("comments%d.xml", legacyN)
			parts.add("xl/"+name, legacyXML(legacy))
			fmt.Fprintf(rels, `<Relationship Id="rId1" Type="%s" Target="../%s"/>`, relCmt, name)
			fmt.Fprintf(ct, `<Override PartName="/xl/%s" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.comments+xml"/>`, name)
		}
		if len(threaded) > 0 {
			name := fmt.Sprintf("threadedComment%d.xml", n)
			parts.add("xl/threadedComments/"+name, threadedXML(threaded, personID))
			fmt.Fprintf(rels, `<Relationship Id="rId2" Type="%s" Target="../threadedComments/%s"/>`, relTC, name)
			fmt.Fprintf(ct, `<Override PartName="/xl/threadedComments/%s" ContentType="application/vnd.ms-excel.threadedcomments+xml"/>`, name)
		}
		rels.WriteString(`</Relationships>`)
		parts.add(fmt.Sprintf("xl/worksheets/_rels/sheet%d.xml.rels", n), rels.String())
	}
	wb.WriteString(`</sheets></workbook>`)

	// The persons part is referenced from the workbook rels.
	next := len(sheets) + 1
	if len(personOrder) > 0 {
		px := &strings.Builder{}
		px.WriteString(`<?xml version="1.0" encoding="UTF-8" standalone="yes"?>` +
			`<personList xmlns="` + nsTC + `">`)
		for _, a := range personOrder {
			fmt.Fprintf(px, `<person displayName="%s" id="%s" userId="%s" providerId="None"/>`, esc(a), persons[a], esc(a))
		}
		px.WriteString(`</personList>`)
		parts.add("xl/persons/person.xml", px.String())
		fmt.Fprintf(wbRels, `<Relationship Id="rId%d" Type="%s" Target="persons/person.xml"/>`, next, relPer)
		fmt.Fprintf(ct, `<Override PartName="/xl/persons/person.xml" ContentType="application/vnd.ms-excel.person+xml"/>`)
		next++
	}
	fmt.Fprintf(wbRels, `<Relationship Id="rId%d" Type="%s/sharedStrings" Target="sharedStrings.xml"/>`, next, nsRel)
	wbRels.WriteString(`</Relationships>`)
	ct.WriteString(`</Types>`)

	ss := &strings.Builder{}
	fmt.Fprintf(ss, `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>`+
		`<sst xmlns="%s" count="%d" uniqueCount="%d">`, nsMain, len(sst), len(sst))
	for _, s := range sst {
		fmt.Fprintf(ss, `<si>%s</si>`, tElem(s))
	}
	ss.WriteString(`</sst>`)

	root := `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>` +
		`<Relationships xmlns="` + nsPkg + `">` +
		`<Relationship Id="rId1" Type="` + nsRel + `/officeDocument" Target="xl/workbook.xml"/></Relationships>`

	// Content types must be first in the archive.
	out := newParts()
	out.add("[Content_Types].xml", ct.String())
	out.add("_rels/.rels", root)
	out.add("xl/workbook.xml", wb.String())
	out.add("xl/_rels/workbook.xml.rels", wbRels.String())
	out.add("xl/sharedStrings.xml", ss.String())
	out.names = append(out.names, parts.names...)
	for k, v := range parts.data {
		out.data[k] = v
	}

	zw := zip.NewWriter(w)
	for _, name := range out.names {
		fw, err := zw.Create(name)
		if err != nil {
			return fmt.Errorf("xlsx: create %s: %w", name, err)
		}
		if _, err := io.WriteString(fw, out.data[name]); err != nil {
			return fmt.Errorf("xlsx: write %s: %w", name, err)
		}
	}
	if err := zw.Close(); err != nil {
		return fmt.Errorf("xlsx: close zip: %w", err)
	}
	return nil
}

func checkSheetNames(sheets []OutSheet) error {
	seen := map[string]bool{}
	for _, sh := range sheets {
		switch {
		case sh.Name == "":
			return errors.New("xlsx: a sheet has no name")
		case utf8.RuneCountInString(sh.Name) > MaxSheetNameRunes:
			return fmt.Errorf("xlsx: sheet name %q is longer than %d characters", sh.Name, MaxSheetNameRunes)
		case strings.ContainsAny(sh.Name, `[]:*?/\`):
			return fmt.Errorf("xlsx: sheet name %q contains one of []:*?/\\", sh.Name)
		}
		folded := strings.ToLower(sh.Name)
		if seen[folded] {
			return fmt.Errorf("xlsx: sheet name %q is used twice", sh.Name)
		}
		seen[folded] = true
	}
	return nil
}

type outParts struct {
	names []string
	data  map[string]string
}

func newParts() *outParts { return &outParts{data: map[string]string{}} }

func (p *outParts) add(name, content string) {
	p.names = append(p.names, name)
	p.data[name] = content
}

type outComment struct {
	c      OutComment
	id     string
	parent string
	mirror bool
}

func legacyXML(cs []outComment) string {
	var authors []string
	idx := map[string]int{}
	for _, c := range cs {
		if _, ok := idx[c.c.Author]; !ok {
			idx[c.c.Author] = len(authors)
			authors = append(authors, c.c.Author)
		}
	}
	b := &strings.Builder{}
	b.WriteString(`<?xml version="1.0" encoding="UTF-8" standalone="yes"?><comments xmlns="` + nsMain + `"><authors>`)
	for _, a := range authors {
		fmt.Fprintf(b, `<author>%s</author>`, esc(a))
	}
	b.WriteString(`</authors><commentList>`)
	for _, c := range cs {
		text := c.c.Text
		if c.mirror {
			text = threadedMirrorPrefix + "\n\nYour version of Excel allows you to read this threaded comment; " +
				"however, any edits to it will get removed if the file is opened in a newer version of Excel.\n\nComment:\n    " + c.c.Text
		}
		fmt.Fprintf(b, `<comment ref="%s" authorId="%d"><text><r><rPr><sz val="9"/></rPr>%s</r></text></comment>`,
			esc(c.c.Ref), idx[c.c.Author], tElem(text))
	}
	b.WriteString(`</commentList></comments>`)
	return b.String()
}

func threadedXML(cs []outComment, personID func(string) string) string {
	b := &strings.Builder{}
	b.WriteString(`<?xml version="1.0" encoding="UTF-8" standalone="yes"?><ThreadedComments xmlns="` + nsTC + `">`)
	for _, c := range cs {
		dt := ""
		if !c.c.At.IsZero() {
			dt = ` dT="` + c.c.At.UTC().Format(time.RFC3339) + `"`
		}
		parent := ""
		if c.parent != "" {
			parent = ` parentId="` + c.parent + `"`
		}
		fmt.Fprintf(b, `<threadedComment ref="%s"%s personId="%s" id="%s"%s><text>%s</text></threadedComment>`,
			esc(c.c.Ref), dt, personID(c.c.Author), c.id, parent, esc(c.c.Text))
	}
	b.WriteString(`</ThreadedComments>`)
	return b.String()
}

// tElem renders a <t> element, preserving surrounding whitespace.
func tElem(s string) string {
	return `<t xml:space="preserve">` + esc(s) + `</t>`
}

func esc(s string) string {
	var b bytes.Buffer
	_ = xml.EscapeText(&b, []byte(s))
	return b.String()
}
