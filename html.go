package gradescope

import (
	"bytes"
	"encoding/xml"
	"fmt"
	"io"
	"regexp"
	"strings"
)

// Scripts and styles contain raw text that the XML tokenizer would treat as markup.
// Match comments as a unit so tags inside them cannot consume real page content.
var rawHTML = regexp.MustCompile(`(?is)<!--.*?-->|<script(?:\s+(?:"[^"]*"|'[^']*'|[^'"<>])*?)?>.*?</script\s*>|<style(?:\s+(?:"[^"]*"|'[^']*'|[^'"<>])*?)?>.*?</style\s*>`)

type element struct {
	tag      string
	value    string
	attrs    []xml.Attr
	children []*element
}

func (r response) document() (*element, error) {
	// A closing wrapper gives the tolerant decoder an end tag even when an
	// HTML fragment ends in a void element or omits its closing tags.
	source := io.MultiReader(
		strings.NewReader("<gradescope-document>"),
		bytes.NewReader(rawHTML.ReplaceAll(r.body, nil)),
		strings.NewReader("</gradescope-document>"),
	)
	decoder := xml.NewDecoder(source)
	decoder.Strict = false
	decoder.Entity = xml.HTMLEntity
	decoder.AutoClose = xml.HTMLAutoClose
	root := &element{}
	stack := []*element{root}
	for {
		token, err := decoder.Token()
		if err == io.EOF {
			return root, nil
		}
		if err != nil {
			return nil, fmt.Errorf("%w: %s: %v", ErrUnexpectedPage, r.url.Path, err)
		}
		parent := stack[len(stack)-1]
		switch item := token.(type) {
		case xml.StartElement:
			child := &element{tag: strings.ToLower(item.Name.Local), attrs: item.Attr}
			parent.children = append(parent.children, child)
			stack = append(stack, child)
		case xml.EndElement:
			stack = stack[:len(stack)-1]
		case xml.CharData:
			parent.children = append(parent.children, &element{value: string(item)})
		}
	}
}

func (e *element) attr(name string) string {
	if e == nil {
		return ""
	}
	for _, attribute := range e.attrs {
		if strings.EqualFold(attribute.Name.Local, name) {
			return attribute.Value
		}
	}
	return ""
}

func (e *element) hasClass(name string) bool {
	for _, class := range strings.Fields(e.attr("class")) {
		if class == name {
			return true
		}
	}
	return false
}

func (e *element) first(match func(*element) bool) *element {
	if e == nil {
		return nil
	}
	for _, child := range e.children {
		if match(child) {
			return child
		}
		if found := child.first(match); found != nil {
			return found
		}
	}
	return nil
}

func (e *element) descendants(match func(*element) bool) []*element {
	var matches []*element
	e.walk(func(child *element) {
		if match(child) {
			matches = append(matches, child)
		}
	})
	return matches
}

func (e *element) walk(visit func(*element)) {
	for _, child := range e.children {
		visit(child)
		child.walk(visit)
	}
}

func (e *element) text() string {
	if e == nil {
		return ""
	}
	var result strings.Builder
	e.walk(func(child *element) {
		result.WriteString(child.value)
		if child.tag == "br" {
			result.WriteByte(' ')
		}
	})
	return strings.Join(strings.Fields(result.String()), " ")
}

func withAttribute(tag, name, value string) func(*element) bool {
	return func(item *element) bool {
		return (tag == "" || item.tag == tag) && item.attr(name) == value
	}
}

func withClass(name string) func(*element) bool {
	return func(item *element) bool { return item.hasClass(name) }
}

func withTag(tag string) func(*element) bool {
	return func(item *element) bool { return item.tag == tag }
}

func loginForm(page *element) *element {
	return page.first(withAttribute("form", "action", "/login"))
}

func protectedDocument(r response) (*element, error) {
	page, err := r.document()
	if err == nil && loginForm(page) != nil {
		return nil, ErrNotAuthenticated
	}
	return page, err
}
