package skydemon

import (
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"unicode/utf8"
)

// element is one XML element with its attributes without a namespace.
type element struct {
	name     xml.Name
	attrs    map[string]string
	children []*element
	text     []byte
}

func (e *element) childrenNamed(name string) []*element {
	var found []*element
	for _, c := range e.children {
		if c.name.Local == name && c.name.Space == e.name.Space {
			found = append(found, c)
		}
	}
	return found
}

// hasTarget reports whether the element or one below it leads to a point.
func (e *element) hasTarget() bool {
	if _, ok := e.attrs["To"]; ok {
		return true
	}
	return slices.ContainsFunc(e.children, (*element).hasTarget)
}

// file names the uploaded file in rejections.
type file struct {
	field string
	name  string
}

func (f file) reject(code, format string, args ...any) *Error {
	return &Error{Code: code, Field: f.field, Message: f.name + " " + fmt.Sprintf(format, args...)}
}

// single returns the only child of a name, nil when there is none and an error when there is more than one.
func (f file) single(parent *element, name string) (*element, *Error) {
	found := parent.childrenNamed(name)
	switch len(found) {
	case 0:
		return nil, nil
	case 1:
		return found[0], nil
	default:
		return nil, f.reject(codeDuplicate, "has more than one %s element", name)
	}
}

type tree struct {
	file

	root  *element
	open  []*element
	count int
}

// document reads the whole file. A DTD, a second root element and a repeated attribute are rejected.
func (f file) document(content string) (*element, *Error) {
	if len(content) > maxFileBytes {
		return nil, f.reject(codeFileTooLarge, "is larger than 2 MiB")
	}
	content = strings.TrimPrefix(content, "\ufeff")
	if !utf8.ValidString(content) {
		return nil, f.reject(codeInvalidXML, "is not UTF-8 text")
	}
	decoder := xml.NewDecoder(strings.NewReader(content))
	doc := tree{file: f}
	for {
		token, err := decoder.Token()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			// the error of the decoder quotes the file, so only the line is kept
			line, _ := decoder.InputPos()
			return nil, f.reject(codeInvalidXML, "is not valid XML (line %d)", line)
		}
		if rejection := doc.add(token); rejection != nil {
			return nil, rejection
		}
	}
	if doc.root == nil {
		return nil, f.reject(codeInvalidXML, "is not an XML document")
	}
	return doc.root, nil
}

func (d *tree) add(token xml.Token) *Error {
	switch t := token.(type) {
	case xml.Directive:
		return d.reject(codeDTD, "has a DTD, which is not accepted")
	case xml.StartElement:
		return d.start(t)
	case xml.EndElement:
		d.open = d.open[:len(d.open)-1]
	case xml.CharData:
		if len(d.open) > 0 {
			e := d.open[len(d.open)-1]
			e.text = append(e.text, t...)
		} else if len(bytes.TrimSpace(t)) > 0 {
			return d.reject(codeInvalidXML, "has text outside of its root element")
		}
	}
	return nil
}

func (d *tree) start(token xml.StartElement) *Error {
	if d.count++; d.count > maxElements {
		return d.reject(codeTooManyElements, "has more than %d elements", maxElements)
	}
	if len(d.open) >= maxDepth {
		return d.reject(codeInvalidXML, "is nested too deeply")
	}
	e, rejection := d.element(token)
	if rejection != nil {
		return rejection
	}
	switch {
	case len(d.open) > 0:
		parent := d.open[len(d.open)-1]
		parent.children = append(parent.children, e)
	case d.root != nil:
		return d.reject(codeInvalidXML, "has more than one root element")
	default:
		d.root = e
	}
	d.open = append(d.open, e)
	return nil
}

func (f file) element(start xml.StartElement) (*element, *Error) {
	if len(start.Attr) > maxAttributes {
		return nil, f.reject(codeInvalidXML, "has an element with more than %d attributes", maxAttributes)
	}
	e := &element{name: start.Name, attrs: make(map[string]string, len(start.Attr))}
	seen := make(map[xml.Name]bool, len(start.Attr))
	for _, a := range start.Attr {
		if seen[a.Name] {
			return nil, f.reject(codeInvalidXML, "repeats an attribute")
		}
		seen[a.Name] = true
		if a.Name.Space == "" {
			e.attrs[a.Name.Local] = a.Value
		}
	}
	return e, nil
}
