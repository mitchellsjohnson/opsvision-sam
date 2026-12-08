package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"sync"

	"github.com/getkin/kin-openapi/openapi3"
)

// apiBaseURL is the path prefix of the generated router.
const apiBaseURL = "/v1"

// strictBodyOps are the operations whose JSON body is checked against its
// schema in the embedded spec before it is decoded: no unknown keys, every
// required key present, null only where the schema is nullable, and arrays
// within maxItems. The generated decoder alone ignores unknown keys and
// turns a missing key into its zero value.
var strictBodyOps = []string{"putCloseConfig", "assignCloseOwners"}

// strictBodySchemas maps a route pattern, as http.Request.Pattern reports
// it, to the request body schema of a strict body operation.
var strictBodySchemas = sync.OnceValues(func() (map[string]*openapi3.Schema, error) {
	spec, err := GetSpec()
	if err != nil {
		return nil, err
	}
	out := map[string]*openapi3.Schema{}
	for p, item := range spec.Paths.Map() {
		for method, op := range item.Operations() {
			if !slices.ContainsFunc(strictBodyOps, func(id string) bool { return strings.EqualFold(id, op.OperationID) }) {
				continue
			}
			if op.RequestBody == nil || op.RequestBody.Value == nil {
				return nil, fmt.Errorf("strict body operation %s has no request body", op.OperationID)
			}
			mt := op.RequestBody.Value.Content.Get("application/json")
			if mt == nil || mt.Schema == nil || mt.Schema.Value == nil {
				return nil, fmt.Errorf("strict body operation %s has no JSON body schema", op.OperationID)
			}
			out[method+" "+apiBaseURL+p] = mt.Schema.Value
		}
	}
	if len(out) != len(strictBodyOps) {
		return nil, fmt.Errorf("found %d of the %d strict body operations in the spec", len(out), len(strictBodyOps))
	}
	return out, nil
})

type strictBodyKey struct{}

// strictBody is a generated-router middleware that checks the body of a
// strict body operation: one JSON value whose keys match its schema. It
// records a refusal for strictBodyError instead of answering, so the
// handler can authorize the caller first.
func strictBody(schemas map[string]*openapi3.Schema) MiddlewareFunc {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			schema, ok := schemas[r.Pattern]
			if !ok {
				next.ServeHTTP(w, r)
				return
			}
			raw, err := io.ReadAll(r.Body)
			if err != nil {
				writeError(w, badRequest("malformed request"))
				return
			}
			r.Body = io.NopCloser(bytes.NewReader(raw))
			if refusal := checkBody(schema, raw); refusal != nil {
				r = r.WithContext(context.WithValue(r.Context(), strictBodyKey{}, refusal))
			}
			next.ServeHTTP(w, r)
		})
	}
}

// strictBodyError returns strictBody's refusal of this request's body, or
// nil. A strict body operation calls it once the caller may act on the
// resource, so an unauthorized caller learns nothing about the schema.
func strictBodyError(ctx context.Context) error {
	if refusal, ok := ctx.Value(strictBodyKey{}).(*apiError); ok {
		return refusal
	}
	return nil
}

func checkBody(schema *openapi3.Schema, raw []byte) *apiError {
	// The typed decoder reads only the first JSON value, so anything after
	// it must be refused here.
	dec := json.NewDecoder(bytes.NewReader(raw))
	var v, rest any
	if dec.Decode(&v) != nil || dec.Decode(&rest) != io.EOF {
		return badRequest("malformed request")
	}
	if v == nil {
		return badRequest("request body is required")
	}
	var pr problems
	checkShape(&pr, "", schema, v)
	if len(pr.list) > 0 {
		return badRequest("request validation failed", pr.list...)
	}
	return nil
}

// checkShape records the keys of v that s does not allow, the required keys
// it lacks, nulls s does not allow, and arrays longer than s's maxItems.
// Value checks are left to the typed decoder and the handler.
func checkShape(pr *problems, path string, s *openapi3.Schema, v any) {
	if v == nil {
		if !nullable(s) {
			pr.add(path, "must not be null")
		}
		return
	}
	switch v := v.(type) {
	case map[string]any:
		props, required := objectShape(s)
		if props == nil {
			return
		}
		keys := make([]string, 0, len(v))
		for k := range v {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		for _, k := range keys {
			if ps, ok := props[k]; ok {
				checkShape(pr, fieldPath(path, k), ps, v[k])
			} else {
				pr.add(fieldPath(path, k), "unknown field")
			}
		}
		for _, k := range required {
			if _, ok := v[k]; !ok {
				pr.add(fieldPath(path, k), "is required")
			}
		}
	case []any:
		items, maxItems := arrayShape(s)
		if maxItems != nil && uint64(len(v)) > *maxItems {
			pr.add(path, "at most %d items", *maxItems)
			return
		}
		if items == nil {
			return
		}
		for i, e := range v {
			checkShape(pr, indexPath(path, i), items, e)
		}
	}
}

func fieldPath(path, key string) string {
	if path == "" {
		return key
	}
	return path + "." + key
}

// flatten returns s and the schemas of its allOf, depth first.
func flatten(s *openapi3.Schema) []*openapi3.Schema {
	out := []*openapi3.Schema{s}
	for _, ref := range s.AllOf {
		if ref != nil && ref.Value != nil {
			out = append(out, flatten(ref.Value)...)
		}
	}
	return out
}

func nullable(s *openapi3.Schema) bool {
	return slices.ContainsFunc(flatten(s), func(x *openapi3.Schema) bool { return x.Nullable })
}

// objectShape returns the properties and required keys of s and its allOf;
// nil properties when s describes no object.
func objectShape(s *openapi3.Schema) (map[string]*openapi3.Schema, []string) {
	var props map[string]*openapi3.Schema
	var required []string
	for _, x := range flatten(s) {
		for k, ref := range x.Properties {
			if ref == nil || ref.Value == nil {
				continue
			}
			if props == nil {
				props = map[string]*openapi3.Schema{}
			}
			props[k] = ref.Value
		}
		required = append(required, x.Required...)
	}
	return props, required
}

// arrayShape returns the item schema and the smallest maxItems of s and its
// allOf.
func arrayShape(s *openapi3.Schema) (*openapi3.Schema, *uint64) {
	var items *openapi3.Schema
	var maxItems *uint64
	for _, x := range flatten(s) {
		if x.Items != nil && x.Items.Value != nil && items == nil {
			items = x.Items.Value
		}
		if x.MaxItems != nil && (maxItems == nil || *x.MaxItems < *maxItems) {
			maxItems = x.MaxItems
		}
	}
	return items, maxItems
}
