package infer

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
)

type jsonKind uint8

const (
	jsonNull jsonKind = iota
	jsonBool
	jsonString
	jsonNumber
	jsonObject
	jsonArray
)

func (k jsonKind) String() string {
	switch k {
	case jsonNull:
		return "null"
	case jsonBool:
		return "boolean"
	case jsonString:
		return "string"
	case jsonNumber:
		return "number"
	case jsonObject:
		return "object"
	default:
		return "array"
	}
}

type member struct {
	key   string
	value *node
}

// node keeps a JSON value with its object keys in document order; text holds a string value or a number literal.
type node struct {
	kind    jsonKind
	text    string
	members []member
	elems   []*node
}

func (n *node) field(key string) *node {
	for i := range n.members {
		if n.members[i].key == key {
			return n.members[i].value
		}
	}
	return nil
}

func (n *node) stringAt(path []string) (string, bool) {
	current := n
	for _, key := range path {
		if current == nil || current.kind != jsonObject {
			return "", false
		}
		current = current.field(key)
	}
	if current == nil || current.kind != jsonString {
		return "", false
	}
	return current.text, true
}

// maxNesting bounds the decoder's recursion, and so the recursion of every later walk over a node.
const maxNesting = 10_000

var (
	errTrailingData = errors.New("data after the JSON value")
	errTooDeep      = fmt.Errorf("nested deeper than %d levels", maxNesting)
)

func parseLine(line []byte) (*node, error) {
	dec := json.NewDecoder(bytes.NewReader(line))
	dec.UseNumber()
	value, err := decodeValue(dec, 0)
	if err != nil {
		return nil, asTooDeep(err)
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		if err == nil {
			return nil, errTrailingData
		}
		return nil, err
	}
	return value, nil
}

// asTooDeep maps encoding/json's own nesting limit, which it reports only through the message of a SyntaxError.
func asTooDeep(err error) error {
	var syntax *json.SyntaxError
	if errors.As(err, &syntax) && strings.Contains(syntax.Error(), "exceeded max depth") {
		return errTooDeep
	}
	return err
}

func decodeValue(dec *json.Decoder, depth int) (*node, error) {
	tok, err := dec.Token()
	if err != nil {
		return nil, err
	}
	switch t := tok.(type) {
	case json.Delim:
		if depth >= maxNesting {
			return nil, errTooDeep
		}
		switch t {
		case '{':
			return decodeObject(dec, depth+1)
		case '[':
			return decodeArray(dec, depth+1)
		default:
			return nil, fmt.Errorf("unexpected %q", rune(t))
		}
	case string:
		return &node{kind: jsonString, text: t}, nil
	case json.Number:
		return &node{kind: jsonNumber, text: t.String()}, nil
	case bool:
		return &node{kind: jsonBool}, nil
	case nil:
		return &node{kind: jsonNull}, nil
	default:
		return nil, fmt.Errorf("unexpected token of type %T", tok)
	}
}

func decodeObject(dec *json.Decoder, depth int) (*node, error) {
	object := &node{kind: jsonObject}
	for dec.More() {
		tok, err := dec.Token()
		if err != nil {
			return nil, err
		}
		key, ok := tok.(string)
		if !ok {
			return nil, fmt.Errorf("object key of type %T", tok)
		}
		value, err := decodeValue(dec, depth)
		if err != nil {
			return nil, err
		}
		object.members = append(object.members, member{key: key, value: value})
	}
	if _, err := dec.Token(); err != nil {
		return nil, err
	}
	return object, nil
}

func decodeArray(dec *json.Decoder, depth int) (*node, error) {
	array := &node{kind: jsonArray}
	for dec.More() {
		value, err := decodeValue(dec, depth)
		if err != nil {
			return nil, err
		}
		array.elems = append(array.elems, value)
	}
	if _, err := dec.Token(); err != nil {
		return nil, err
	}
	return array, nil
}

func isIntegerLiteral(text string) bool {
	return !strings.ContainsAny(text, ".eE")
}
