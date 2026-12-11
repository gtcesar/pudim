package apiexchange

import (
	"encoding/json"
	"fmt"
	"math"
	"strings"
	"time"

	"go.yaml.in/yaml/v3"
)

// fromYAML turns a YAML document into the JSON the readers take, so
// that each format is read one way whatever it was written in.
func fromYAML(data []byte) ([]byte, error) {
	var doc any
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return nil, fmt.Errorf("apiexchange: the file is neither JSON nor valid YAML: %v", err)
	}
	if _, ok := doc.(map[string]any); !ok {
		if _, ok := doc.(map[any]any); !ok {
			return nil, fmt.Errorf("apiexchange: the file is not a collection: it is neither JSON, YAML with fields, nor a curl command")
		}
	}
	return json.Marshal(plain(doc))
}

// plain makes what the YAML decoder returns into what JSON can hold.
// YAML allows keys that are not text (the 200 of an OpenAPI response is
// a number) and has values JSON lacks.
func plain(v any) any {
	switch t := v.(type) {
	case map[string]any:
		for k, item := range t {
			t[k] = plain(item)
		}
		return t
	case map[any]any:
		out := make(map[string]any, len(t))
		for k, item := range t {
			out[fmt.Sprint(k)] = plain(item)
		}
		return out
	case []any:
		for i, item := range t {
			t[i] = plain(item)
		}
		return t
	case time.Time:
		// A date written without quotes. The text it had is gone, so
		// it is written back the usual way.
		if t.Hour() == 0 && t.Minute() == 0 && t.Second() == 0 && t.Nanosecond() == 0 {
			return t.Format("2006-01-02")
		}
		return t.Format(time.RFC3339)
	case float64:
		if math.IsNaN(t) || math.IsInf(t, 0) {
			return fmt.Sprint(t)
		}
	}
	return v
}

// ---- Insomnia 5, which is YAML and nested instead of a flat list

func isInsomnia5(top map[string]json.RawMessage) bool {
	return strings.Contains(text(top["type"]), "insomnia.rest/5")
}

type ins5File struct {
	Type       string     `json:"type"`
	Name       string     `json:"name"`
	Meta       ins5Meta   `json:"meta"`
	Collection []ins5Item `json:"collection"`
	Envs       *ins5Env   `json:"environments"`
}

type ins5Meta struct {
	Description string  `json:"description"`
	SortKey     float64 `json:"sortKey"`
}

type ins5Item struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	Meta        ins5Meta        `json:"meta"`
	Children    []ins5Item      `json:"children"`
	Method      string          `json:"method"`
	URL         *string         `json:"url"`
	Headers     []insPair       `json:"headers"`
	Parameters  []insPair       `json:"parameters"`
	Body        insBody         `json:"body"`
	Auth        insAuth         `json:"authentication"`
	Scripts     json.RawMessage `json:"scripts"`
}

type ins5Env struct {
	Name string    `json:"name"`
	Data obj       `json:"data"`
	Subs []ins5Env `json:"subEnvironments"`
}

// insomnia5 rewrites the nested document as the flat list of resources
// the format 4 reader takes: one reader then knows what a request is.
func insomnia5(data []byte) ([]byte, int, error) {
	var in ins5File
	if err := json.Unmarshal(data, &in); err != nil {
		return nil, 0, fmt.Errorf("apiexchange: %v", err)
	}
	if !strings.HasPrefix(in.Type, "collection.insomnia.rest/") {
		return nil, 0, fmt.Errorf("apiexchange: this Insomnia file is a %q, not a collection", in.Type)
	}
	const workspace = "wrk"
	resources := []obj{{"_id": workspace, "_type": "workspace", "name": in.Name, "description": in.Meta.Description}}
	n, scripts := 0, 0
	var walk func(items []ins5Item, parent string)
	walk = func(items []ins5Item, parent string) {
		for _, it := range items {
			n++
			id := fmt.Sprintf("item_%d", n)
			doc := it.Description
			if doc == "" {
				doc = it.Meta.Description
			}
			base := obj{"_id": id, "parentId": parent, "name": it.Name, "description": doc,
				"metaSortKey": it.Meta.SortKey, "authentication": it.Auth}
			switch {
			case it.Children != nil || (it.URL == nil && it.Method == ""):
				base["_type"] = "request_group"
				resources = append(resources, base)
				walk(it.Children, id)
			case it.Method == "":
				// gRPC and WebSocket requests have an address and no method.
				base["_type"] = "other_request"
				if u := strings.ToLower(*orEmpty(it.URL)); strings.HasPrefix(u, "ws://") || strings.HasPrefix(u, "wss://") {
					base["_type"], base["url"], base["headers"] = "websocket_request", *it.URL, it.Headers
				}
				resources = append(resources, base)
			default:
				base["_type"], base["method"], base["url"] = "request", it.Method, *orEmpty(it.URL)
				base["headers"], base["parameters"], base["body"] = it.Headers, it.Parameters, it.Body
				resources = append(resources, base)
				if s := strings.TrimSpace(string(it.Scripts)); s != "" && s != "null" && s != "{}" {
					scripts++
				}
			}
		}
	}
	walk(in.Collection, workspace)
	if env := in.Envs; env != nil {
		resources = append(resources, obj{"_id": "env", "_type": "environment", "parentId": workspace, "name": env.Name, "data": env.Data})
		for i, sub := range env.Subs {
			resources = append(resources, obj{"_id": fmt.Sprintf("env_%d", i), "_type": "environment", "parentId": "env",
				"name": sub.Name, "data": sub.Data, "metaSortKey": i})
		}
	}
	out, err := json.Marshal(obj{"_type": "export", "__export_format": 4, "resources": resources})
	return out, scripts, err
}

func orEmpty(s *string) *string {
	if s == nil {
		empty := ""
		return &empty
	}
	return s
}
