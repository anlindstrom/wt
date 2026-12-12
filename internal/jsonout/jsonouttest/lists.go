// Package jsonouttest checks the types --json prints. Only tests import it; it
// is never linked into wt.
package jsonouttest

import (
	"bytes"
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"strings"

	"github.com/anlindstrom/wt/schema"
	"github.com/santhosh-tekuri/jsonschema/v6"
)

// ListGaps is what is wrong with the list fields in the JSON of roots: each is
// a jsonout.List, or a plain slice that nullable or notYetConverted names.
// nullable gives where a schema lets the field be null,
// "sweep.v1.json#/$defs/item/properties/restoreCommand", and that is checked.
// A field is named by the type that declares it, "retire.SweepItem.Kept".
func ListGaps(roots []any, nullable map[string]string, notYetConverted []string) []string {
	var gaps []string
	gap := func(name, format string, args ...any) { gaps = append(gaps, name+" "+fmt.Sprintf(format, args...)) }
	plainSlices := map[string]reflect.StructField{}
	for name, f := range jsonFields(roots) {
		omitted := strings.Contains(f.Tag.Get("json"), ",omit")
		switch {
		case f.Type.Kind() != reflect.Slice:
		case !printsArrayWhenNil(f.Type) && !omitted:
			plainSlices[name] = f
		case printsArrayWhenNil(f.Type) && omitted:
			gap(name, "is a List its tag omits when empty")
		}
	}
	for name, f := range plainSlices {
		if pointer, ok := nullable[name]; ok {
			if err := allowsNull(pointer, f); err != nil {
				gap(name, "is listed as nullable: %v", err)
			}
		} else if !slices.Contains(notYetConverted, name) {
			gap(name, "is a plain slice: make it a jsonout.List, or list it as nullable")
		}
	}
	for name := range nullable {
		if _, ok := plainSlices[name]; !ok {
			gap(name, "is listed as nullable, but is no plain slice")
		}
	}
	for _, name := range notYetConverted {
		if _, ok := plainSlices[name]; !ok {
			gap(name, "is listed as not yet converted, but is no plain slice")
		}
	}
	slices.Sort(gaps)
	return gaps
}

// printsArrayWhenNil tells a jsonout.List from a plain slice, which prints null.
func printsArrayWhenNil(list reflect.Type) bool {
	printed, err := json.Marshal(reflect.Zero(list).Interface())
	return err == nil && string(printed) == "[]"
}

// allowsNull is why the schema at pointer does not let f be null, nil when it
// does.
func allowsNull(pointer string, f reflect.StructField) error {
	file, path, _ := strings.Cut(pointer, "#")
	if key, _, _ := strings.Cut(f.Tag.Get("json"), ","); !strings.HasSuffix(path, "/properties/"+key) {
		return fmt.Errorf("%s is not its property %q", pointer, key)
	}
	docs := schema.All()
	i := slices.IndexFunc(docs, func(d schema.Doc) bool { return d.File == file })
	if i < 0 {
		return fmt.Errorf("no current schema %s", file)
	}
	doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(docs[i].Bytes))
	if err != nil {
		return err
	}
	c := jsonschema.NewCompiler()
	if err := c.AddResource(docs[i].ID(), doc); err != nil {
		return err
	}
	property, err := c.Compile(docs[i].ID() + "#" + path)
	if err != nil {
		return err
	}
	if property.Validate(nil) != nil {
		return fmt.Errorf("%s does not allow null", pointer)
	}
	return nil
}

// jsonFields is every field encoding/json writes for a value of roots' types,
// by the name of the type that declares it and its own.
func jsonFields(roots []any) map[string]reflect.StructField {
	fields := map[string]reflect.StructField{}
	visited := map[reflect.Type]bool{}
	var visit func(typ reflect.Type)
	visit = func(typ reflect.Type) {
		switch typ.Kind() {
		case reflect.Pointer, reflect.Slice, reflect.Array, reflect.Map:
			visit(typ.Elem())
		case reflect.Struct:
			if visited[typ] {
				return
			}
			visited[typ] = true
			for i := range typ.NumField() {
				f := typ.Field(i)
				if f.Tag.Get("json") == "-" || !f.IsExported() && !f.Anonymous {
					continue
				}
				fields[typ.String()+"."+f.Name] = f
				visit(f.Type)
			}
		}
	}
	for _, root := range roots {
		visit(reflect.TypeOf(root))
	}
	return fields
}
