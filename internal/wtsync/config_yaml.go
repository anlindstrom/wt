package wtsync

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"reflect"
	"strings"

	"go.yaml.in/yaml/v4"
)

// decodeConfig reads the one document of a declaration. A file with none is an
// empty declaration.
func decodeConfig(data []byte) (Config, error) {
	var cfg Config
	loader, err := yaml.NewLoader(bytes.NewReader(data), yaml.WithKnownFields())
	if err != nil {
		return cfg, err
	}
	err = loader.Load(&cfg)
	if errors.Is(err, io.EOF) {
		return cfg, nil
	}
	if err != nil {
		return cfg, explain(err, data)
	}
	var second yaml.Node
	if err := loader.Load(&second); err == nil {
		return cfg, errors.New(`more than one YAML document: a declaration is one, so merge them and take out the "---" between them`)
	} else if !errors.Is(err, io.EOF) {
		return cfg, err
	}
	return cfg, nil
}

// explain is err, the loader's for data, with each key that Config does not
// have named, and the keys that can stand in its place.
func explain(err error, data []byte) error {
	var found *yaml.LoadErrors
	if !errors.As(err, &found) {
		return err
	}
	loader, lerr := yaml.NewLoader(bytes.NewReader(data))
	if lerr != nil {
		return err
	}
	var root yaml.Node
	if loader.Load(&root) != nil {
		return err
	}
	keys := unknownKeys{said: map[loaderError]string{}, read: map[readAs]bool{}}
	keys.find(&root, reflect.TypeFor[Config]())
	var said []string
	for _, e := range found.Errors {
		message := e.Message
		if unknown, ok := keys.said[loaderError{e.Mark.Line, e.Mark.Column, message}]; ok {
			message = unknown
		}
		said = append(said, fmt.Sprintf("line %d: %s", e.Mark.Line, message))
	}
	return errors.New(strings.Join(said, "; "))
}

type loaderError struct {
	line, column int
	message      string
}

type readAs struct {
	node *yaml.Node
	t    reflect.Type
}

// unknownKeys is what to say of each key the type it is read into lacks, by
// the loader's error for it. read is the nodes already searched: an alias can
// lead back to one.
type unknownKeys struct {
	said map[loaderError]string
	read map[readAs]bool
}

// find searches node, which is read into a t.
func (u unknownKeys) find(node *yaml.Node, t reflect.Type) {
	if node.Kind == yaml.AliasNode {
		node = node.Alias
	}
	if u.read[readAs{node, t}] {
		return
	}
	u.read[readAs{node, t}] = true
	switch {
	case node.Kind == yaml.DocumentNode:
		u.find(node.Content[0], t)
	case node.Kind == yaml.SequenceNode && t.Kind() == reflect.Slice:
		for _, item := range node.Content {
			u.find(item, t.Elem())
		}
	case node.Kind == yaml.SequenceNode && t.Kind() == reflect.Struct: // the mappings of a merge key
		for _, item := range node.Content {
			u.find(item, t)
		}
	case node.Kind == yaml.MappingNode && t.Kind() == reflect.Struct:
		u.findIn(node, t)
	}
}

// findIn searches a mapping that is read into the struct t.
func (u unknownKeys) findIn(mapping *yaml.Node, t reflect.Type) {
	var known []string
	fields := map[string]reflect.Type{}
	for f := range t.Fields() {
		if name := f.Tag.Get("yaml"); name != "" {
			known, fields[name] = append(known, name), f.Type
		}
	}
	for i := 0; i < len(mapping.Content); i += 2 {
		key, value := mapping.Content[i], mapping.Content[i+1]
		if key.Tag == "!!merge" {
			u.find(value, t)
			continue
		}
		var name string
		if key.Decode(&name) != nil {
			continue // no name: what the loader says of it stands
		}
		if field, ok := fields[name]; ok {
			u.find(value, field)
		} else {
			u.said[loaderError{key.Line, key.Column, fmt.Sprintf("field %s not found in type %s", name, t)}] =
				fmt.Sprintf("unknown key %q: the keys here are %s", name, strings.Join(known, ", "))
		}
	}
}
