// Package schemagen generates the JSON Schema (draft 2020-12) files in
// ../schema from the sdk types by reflection, so the schemas cannot drift from
// the Go types unnoticed (see the drift test).
//
// Mapping: a struct is a closed object whose required properties are the
// fields without omitempty; string/int/float/bool map to their JSON types; a
// type with an Enum() []string method becomes a string enum; time.Time is a
// date-time string; pointers map to their element; slices to arrays; maps to
// objects; any and json.RawMessage accept any value. A `jsonschema` struct tag
// adds keywords: minLength, minimum, minItems (integers) and pattern.
package schemagen

import (
	"bytes"
	"encoding/json"
	"fmt"
	"reflect"
	"strconv"
	"strings"
	"time"

	"github.com/JerryBalmer1/terraform-provider-ansible/sdk/event"
	"github.com/JerryBalmer1/terraform-provider-ansible/sdk/plan"
)

// BaseURL prefixes every schema $id. Relative $refs between the files
// resolve against it.
const BaseURL = "https://raw.githubusercontent.com/JerryBalmer1/terraform-provider-ansible/main/schema/"

const draft = "https://json-schema.org/draft/2020-12/schema"

// EnvelopeFile is the envelope schema's file name.
const EnvelopeFile = "event.envelope.schema.json"

// PlanFile is the plan document schema's file name.
const PlanFile = "plan.schema.json"

// PayloadFile returns the payload schema file name for kind k.
func PayloadFile(k event.Kind) string { return "event." + string(k) + ".schema.json" }

type enumer interface{ Enum() []string }

var (
	enumType = reflect.TypeFor[enumer]()
	timeType = reflect.TypeFor[time.Time]()
	rawType  = reflect.TypeFor[json.RawMessage]()
)

// Files returns every schema file, keyed by file name, as written to disk
// (two-space indent, trailing newline).
func Files() (map[string][]byte, error) {
	docs := map[string]map[string]any{}

	env, err := typeSchema(reflect.TypeFor[event.Envelope]())
	if err != nil {
		return nil, err
	}
	// Each kind's payload is validated against its own file.
	var branches []any
	for _, k := range event.Kinds() {
		branches = append(branches, map[string]any{
			"if":   map[string]any{"properties": map[string]any{"kind": map[string]any{"const": string(k)}}},
			"then": map[string]any{"properties": map[string]any{"payload": map[string]any{"$ref": PayloadFile(k)}}},
		})
	}
	env["allOf"] = branches
	env["properties"].(map[string]any)["payload"] = map[string]any{"type": "object"}
	docs[EnvelopeFile] = withHeader(env, EnvelopeFile, "Event envelope",
		"One event about one node of the run tree. schema_version "+event.SchemaVersion+".")

	for _, k := range event.Kinds() {
		t := reflect.TypeOf(event.NewPayload(k)).Elem()
		s, err := typeSchema(t)
		if err != nil {
			return nil, err
		}
		docs[PayloadFile(k)] = withHeader(s, PayloadFile(k), "event."+t.Name(),
			"Payload of a "+string(k)+" event.")
	}

	ps, err := typeSchema(reflect.TypeFor[plan.Plan]())
	if err != nil {
		return nil, err
	}
	docs[PlanFile] = withHeader(ps, PlanFile, "Plan",
		"A structured plan handed over for execution. schema_version "+plan.SchemaVersion+".")

	out := map[string][]byte{}
	for name, d := range docs {
		var buf bytes.Buffer
		enc := json.NewEncoder(&buf)
		enc.SetEscapeHTML(false)
		enc.SetIndent("", "  ")
		if err := enc.Encode(d); err != nil {
			return nil, fmt.Errorf("schemagen: encode %s: %w", name, err)
		}
		out[name] = buf.Bytes()
	}
	return out, nil
}

func withHeader(s map[string]any, file, title, desc string) map[string]any {
	s["$schema"] = draft
	s["$id"] = BaseURL + file
	s["title"] = title
	s["description"] = desc
	return s
}

func typeSchema(t reflect.Type) (map[string]any, error) {
	if t.Implements(enumType) && t.Kind() == reflect.String {
		vals := reflect.Zero(t).Interface().(enumer).Enum()
		return map[string]any{"type": "string", "enum": vals}, nil
	}
	switch t {
	case timeType:
		return map[string]any{"type": "string", "format": "date-time"}, nil
	case rawType:
		return map[string]any{}, nil
	}
	switch t.Kind() {
	case reflect.Pointer:
		return typeSchema(t.Elem())
	case reflect.String:
		return map[string]any{"type": "string"}, nil
	case reflect.Bool:
		return map[string]any{"type": "boolean"}, nil
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		return map[string]any{"type": "integer"}, nil
	case reflect.Float32, reflect.Float64:
		return map[string]any{"type": "number"}, nil
	case reflect.Interface:
		return map[string]any{}, nil
	case reflect.Slice, reflect.Array:
		items, err := typeSchema(t.Elem())
		if err != nil {
			return nil, err
		}
		return map[string]any{"type": "array", "items": items}, nil
	case reflect.Map:
		if t.Key().Kind() != reflect.String {
			return nil, fmt.Errorf("schemagen: %s: map keys must be strings", t)
		}
		vals, err := typeSchema(t.Elem())
		if err != nil {
			return nil, err
		}
		s := map[string]any{"type": "object"}
		if len(vals) > 0 {
			s["additionalProperties"] = vals
		}
		return s, nil
	case reflect.Struct:
		return structSchema(t)
	}
	return nil, fmt.Errorf("schemagen: unsupported type %s", t)
}

func structSchema(t reflect.Type) (map[string]any, error) {
	props := map[string]any{}
	required := []string{}
	for i := range t.NumField() {
		f := t.Field(i)
		if !f.IsExported() || f.Anonymous {
			if f.Anonymous {
				return nil, fmt.Errorf("schemagen: %s.%s: embedded fields are not supported", t.Name(), f.Name)
			}
			continue
		}
		name, opts, _ := strings.Cut(f.Tag.Get("json"), ",")
		if name == "-" {
			continue
		}
		if name == "" {
			name = f.Name
		}
		s, err := typeSchema(f.Type)
		if err != nil {
			return nil, fmt.Errorf("schemagen: %s.%s: %w", t.Name(), f.Name, err)
		}
		if err := applyTag(s, f.Tag.Get("jsonschema")); err != nil {
			return nil, fmt.Errorf("schemagen: %s.%s: %w", t.Name(), f.Name, err)
		}
		props[name] = s
		if !strings.Contains(","+opts+",", ",omitempty,") {
			required = append(required, name)
		}
	}
	return map[string]any{
		"type":                 "object",
		"properties":           props,
		"required":             required,
		"additionalProperties": false,
	}, nil
}

func applyTag(s map[string]any, tag string) error {
	if tag == "" {
		return nil
	}
	for _, kv := range strings.Split(tag, ",") {
		k, v, ok := strings.Cut(kv, "=")
		if !ok {
			return fmt.Errorf("bad jsonschema tag %q", kv)
		}
		switch k {
		case "minLength", "minimum", "minItems":
			n, err := strconv.Atoi(v)
			if err != nil {
				return fmt.Errorf("jsonschema %s: %w", k, err)
			}
			s[k] = n
		case "pattern":
			s[k] = v
		default:
			return fmt.Errorf("unknown jsonschema keyword %q", k)
		}
	}
	return nil
}
