package ai

import (
	"fmt"
	"math"
	"slices"
	"sort"
)

// Schema helpers for strict structured output: every property is required
// and no others are allowed.

// Object is a JSON schema object with the given properties.
func Object(props map[string]any) map[string]any {
	req := make([]string, 0, len(props))
	for k := range props {
		req = append(req, k)
	}
	// Sorted, so the same schema is sent every time (and cached).
	sort.Strings(req)
	return map[string]any{"type": "object", "properties": props, "required": req, "additionalProperties": false}
}

// String is a string schema, with an optional enum.
func String(enum ...string) map[string]any {
	if len(enum) > 0 {
		return map[string]any{"type": "string", "enum": enum}
	}
	return map[string]any{"type": "string"}
}

// Integer is an integer schema.
func Integer() map[string]any { return map[string]any{"type": "integer"} }

// Boolean is a boolean schema.
func Boolean() map[string]any { return map[string]any{"type": "boolean"} }

// Array is an array schema.
func Array(items map[string]any) map[string]any {
	return map[string]any{"type": "array", "items": items}
}

// Validate checks a decoded JSON value against the subset of JSON Schema
// these helpers build: type, properties, required, additionalProperties
// false, enum and items.
func Validate(schema map[string]any, v any) error { return check(schema, v, "answer") }

func check(schema map[string]any, v any, path string) error {
	switch schema["type"] {
	case "object":
		obj, ok := v.(map[string]any)
		if !ok {
			return fmt.Errorf("%s: want an object", path)
		}
		props, _ := schema["properties"].(map[string]any)
		for _, k := range strs(schema["required"]) {
			if _, ok := obj[k]; !ok {
				return fmt.Errorf("%s: %q is missing", path, k)
			}
		}
		for k, val := range obj {
			sub, ok := props[k].(map[string]any)
			if !ok {
				if schema["additionalProperties"] == false {
					return fmt.Errorf("%s: unexpected %q", path, k)
				}
				continue
			}
			if err := check(sub, val, path+"."+k); err != nil {
				return err
			}
		}
	case "array":
		arr, ok := v.([]any)
		if !ok {
			return fmt.Errorf("%s: want an array", path)
		}
		if items, ok := schema["items"].(map[string]any); ok {
			for i, it := range arr {
				if err := check(items, it, fmt.Sprintf("%s[%d]", path, i)); err != nil {
					return err
				}
			}
		}
	case "string":
		s, ok := v.(string)
		if !ok {
			return fmt.Errorf("%s: want a string", path)
		}
		if enum := strs(schema["enum"]); len(enum) > 0 && !slices.Contains(enum, s) {
			return fmt.Errorf("%s: %q isn't one of %v", path, s, enum)
		}
	case "integer":
		n, ok := v.(float64)
		if !ok || n != math.Trunc(n) {
			return fmt.Errorf("%s: want a whole number", path)
		}
	case "number":
		if _, ok := v.(float64); !ok {
			return fmt.Errorf("%s: want a number", path)
		}
	case "boolean":
		if _, ok := v.(bool); !ok {
			return fmt.Errorf("%s: want true or false", path)
		}
	}
	return nil
}

// strs reads a []string or []any of strings.
func strs(v any) []string {
	switch t := v.(type) {
	case []string:
		return t
	case []any:
		out := make([]string, 0, len(t))
		for _, x := range t {
			if s, ok := x.(string); ok {
				out = append(out, s)
			}
		}
		return out
	}
	return nil
}
