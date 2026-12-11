package apiexchange

import (
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strings"

	"github.com/gtcesar/pudim/internal/apiclient"
)

// Insomnia's export, format 4: one JSON file with a flat list of
// resources that point at their parents.

type insExport struct {
	Type      string        `json:"_type"`
	Format    int           `json:"__export_format"`
	Resources []insResource `json:"resources"`
}

type insResource struct {
	ID          string  `json:"_id"`
	Type        string  `json:"_type"`
	ParentID    string  `json:"parentId"`
	Name        string  `json:"name"`
	Description string  `json:"description"`
	SortKey     float64 `json:"metaSortKey"`

	Method     string    `json:"method"`
	URL        string    `json:"url"`
	Headers    []insPair `json:"headers"`
	Parameters []insPair `json:"parameters"`
	Body       insBody   `json:"body"`
	Auth       insAuth   `json:"authentication"`
	Data       obj       `json:"data"`
	Scope      string    `json:"scope"`
}

type insPair struct {
	Name     string `json:"name"`
	Value    string `json:"value"`
	Disabled bool   `json:"disabled"`
	Type     string `json:"type"`
	FileName string `json:"fileName"`
}

type insBody struct {
	MimeType string    `json:"mimeType"`
	Text     string    `json:"text"`
	Params   []insPair `json:"params"`
	FileName string    `json:"fileName"`
}

type insAuth struct {
	Type     string `json:"type"`
	Token    string `json:"token"`
	Prefix   string `json:"prefix"`
	Username string `json:"username"`
	Password string `json:"password"`
	Key      string `json:"key"`
	Value    string `json:"value"`
	AddTo    string `json:"addTo"`
	Disabled bool   `json:"disabled"`
	// OAuth 2.0
	GrantType         string `json:"grantType"`
	AccessTokenURL    string `json:"accessTokenUrl"`
	AuthorizationURL  string `json:"authorizationUrl"`
	ClientID          string `json:"clientId"`
	ClientSecret      string `json:"clientSecret"`
	Scope             string `json:"scope"`
	Audience          string `json:"audience"`
	RedirectURL       string `json:"redirectUrl"`
	CredentialsInBody bool   `json:"credentialsInBody"`
}

var (
	// {{ _.name }} is how Insomnia writes {{name}}.
	insRef = regexp.MustCompile(`\{\{\s*_\.([^{}]+?)\s*\}\}`)
	insTag = regexp.MustCompile(`\{%.*?%\}`)
)

func parseInsomnia(data []byte) (*Bundle, error) {
	var top map[string]json.RawMessage
	scripts := 0
	if json.Unmarshal(data, &top) == nil && isInsomnia5(top) {
		var err error
		if data, scripts, err = insomnia5(data); err != nil {
			return nil, err
		}
	}
	var in insExport
	if err := json.Unmarshal(data, &in); err != nil {
		return nil, fmt.Errorf("apiexchange: %v", err)
	}
	if in.Type != "export" || len(in.Resources) == 0 {
		return nil, fmt.Errorf("apiexchange: this is not an Insomnia export (format 4 or 5)")
	}
	b := &Bundle{Variables: map[string]string{}}
	b.counted(scripts, "one request has scripts, which were left out: Pudim runs no scripts",
		"%d requests have scripts, which were left out: Pudim runs no scripts")
	byID := map[string]*insResource{}
	children := map[string][]*insResource{}
	for i := range in.Resources {
		r := &in.Resources[i]
		byID[r.ID] = r
		children[r.ParentID] = append(children[r.ParentID], r)
	}
	for _, list := range children {
		sort.SliceStable(list, func(i, j int) bool { return list[i].SortKey < list[j].SortKey })
	}
	var workspaces []*insResource
	for i := range in.Resources {
		if in.Resources[i].Type == "workspace" {
			workspaces = append(workspaces, &in.Resources[i])
		}
	}
	if len(workspaces) == 0 {
		return nil, fmt.Errorf("apiexchange: the export has no workspace")
	}
	if len(workspaces) > 1 {
		b.note("the export holds %d workspaces; they were put together in one collection", len(workspaces))
	}
	b.Name, b.Doc = workspaces[0].Name, workspaces[0].Description

	tags, nested, auths, other, payloads := 0, 0, 0, 0, 0
	clean := func(s string) string {
		s = insRef.ReplaceAllString(s, "{{$1}}")
		if strings.Contains(s, "{%") {
			tags += len(insTag.FindAllString(s, -1))
		}
		return s
	}
	flat := func(data obj) map[string]string {
		out := map[string]string{}
		for name, v := range data {
			switch t := v.(type) {
			case string:
				out[name] = clean(t)
			case float64, bool:
				out[name] = fmt.Sprint(t)
			case nil:
				out[name] = ""
			default:
				nested++
			}
		}
		return out
	}
	auth := func(a insAuth) *apiclient.Auth {
		if a.Disabled {
			return nil
		}
		switch a.Type {
		case "":
			return nil
		case "none":
			return &apiclient.Auth{Type: apiclient.AuthNone}
		case "bearer":
			return &apiclient.Auth{Type: apiclient.AuthBearer, Token: a.Token}
		case "basic":
			return &apiclient.Auth{Type: apiclient.AuthBasic, Username: a.Username, Password: a.Password}
		case "apikey":
			out := &apiclient.Auth{Type: apiclient.AuthAPIKey, Key: a.Key, Value: a.Value}
			if strings.HasPrefix(a.AddTo, "query") {
				out.In = "query"
			}
			return out
		case "oauth2":
			in := ""
			if a.CredentialsInBody {
				in = "body"
			}
			// The redirect address is left out: Insomnia's own would
			// not come back to Pudim.
			if out := oauth2(a.GrantType, apiclient.Auth{TokenURL: a.AccessTokenURL, AuthURL: a.AuthorizationURL, ClientID: a.ClientID,
				ClientSecret: a.ClientSecret, Scope: a.Scope, Audience: a.Audience, Username: a.Username, Password: a.Password, ClientIn: in}); out != nil {
				return out
			}
		}
		auths++
		return nil
	}

	var walk func(parent string, path []string)
	walk = func(parent string, path []string) {
		for _, res := range children[parent] {
			switch res.Type {
			case "request_group":
				sub := append(append([]string{}, path...), res.Name)
				b.Folders = append(b.Folders, FolderInfo{Path: sub, Doc: res.Description, Auth: auth(res.Auth)})
				walk(res.ID, sub)
			case "websocket_request":
				// The address, the headers and the authentication; the
				// messages are kept apart, as payloads with no order.
				r := &apiclient.Request{Name: res.Name, Method: "GET", URL: res.URL, Doc: res.Description, Auth: auth(res.Auth)}
				for _, h := range res.Headers {
					if h.Name != "" {
						r.Headers = append(r.Headers, apiclient.Pair{Name: h.Name, Value: h.Value, Disabled: h.Disabled})
					}
				}
				eachText(r, clean)
				b.Requests = append(b.Requests, Entry{Folder: path, Request: r})
				// Its saved messages hang under it.
				payloads += len(children[res.ID])
			case "request":
				r := &apiclient.Request{Name: res.Name, Method: strings.ToUpper(res.Method), URL: res.URL, Doc: res.Description}
				if r.Method == "" {
					r.Method = "GET"
				}
				r.Auth = auth(res.Auth)
				for _, h := range res.Headers {
					if h.Name != "" {
						r.Headers = append(r.Headers, apiclient.Pair{Name: h.Name, Value: h.Value, Disabled: h.Disabled})
					}
				}
				for _, p := range res.Parameters {
					if p.Name != "" {
						r.Params = append(r.Params, apiclient.Pair{Name: p.Name, Value: p.Value, Disabled: p.Disabled})
					}
				}
				r.Body = insToBody(res.Body)
				if r.Body != nil {
					kept := r.Headers[:0]
					for _, h := range r.Headers {
						if strings.EqualFold(h.Name, "Content-Type") && !h.Disabled {
							if r.Body.Type != apiclient.BodyMultipart && !sameMedia(h.Value, r.Body.Type) && r.Body.ContentType == "" {
								r.Body.ContentType = h.Value
							}
							continue
						}
						kept = append(kept, h)
					}
					if r.Headers = kept; len(kept) == 0 {
						r.Headers = nil
					}
				}
				eachText(r, clean)
				b.Requests = append(b.Requests, Entry{Folder: path, Request: r})
			case "environment":
				// The base environment belongs to the collection; the
				// ones under it are the environments one picks.
				if byID[res.ParentID] != nil && byID[res.ParentID].Type == "environment" {
					continue
				}
				for name, value := range flat(res.Data) {
					b.Variables[name] = value
				}
				for _, sub := range children[res.ID] {
					if sub.Type == "environment" {
						b.Environments = append(b.Environments, Env{Name: sub.Name, Variables: flat(sub.Data)})
					}
				}
			case "cookie_jar", "api_spec", "workspace":
			default:
				other++
			}
		}
	}
	for _, w := range workspaces {
		walk(w.ID, nil)
	}
	for i := range b.Folders {
		eachAuth(b.Folders[i].Auth, clean)
	}
	b.counted(tags, "one template tag ({% ... %}) was left as text: Pudim has no equivalent",
		"%d template tags ({%% ... %%}) were left as text: Pudim has no equivalent")
	b.counted(nested, "one environment value that is an object or a list was left out",
		"%d environment values that are objects or lists were left out")
	b.counted(auths, "one authentication of a kind Pudim does not have (digest, AWS, OAuth's implicit grant and others) was left out",
		"%d authentications of a kind Pudim does not have (digest, AWS, OAuth's implicit grant and others) were left out")
	b.counted(payloads, "one saved WebSocket message was left out: Insomnia keeps them apart from the request",
		"%d saved WebSocket messages were left out: Insomnia keeps them apart from the request")
	b.counted(other, "one resource that is not a request (a gRPC request, a test suite) was left out",
		"%d resources that are not requests (gRPC or WebSocket requests, test suites) were left out")
	return b, nil
}

func insToBody(in insBody) *apiclient.Body {
	media := strings.ToLower(in.MimeType)
	switch {
	case media == "" && in.Text == "" && len(in.Params) == 0:
		return nil
	case media == "application/x-www-form-urlencoded":
		out := &apiclient.Body{Type: apiclient.BodyForm}
		for _, p := range in.Params {
			out.Form = append(out.Form, apiclient.Pair{Name: p.Name, Value: p.Value, Disabled: p.Disabled})
		}
		return out
	case media == "multipart/form-data":
		out := &apiclient.Body{Type: apiclient.BodyMultipart}
		for _, p := range in.Params {
			part := apiclient.Part{Name: p.Name, Disabled: p.Disabled}
			if p.Type == "file" {
				part.File = p.FileName
			} else {
				part.Value = p.Value
			}
			out.Parts = append(out.Parts, part)
		}
		return out
	case media == "application/octet-stream" && in.FileName != "":
		return &apiclient.Body{Type: apiclient.BodyFile, File: in.FileName}
	case media == "application/graphql":
		// Kept as the JSON that goes out: {"query": ..., "variables": ...}.
		var q struct {
			Query     string          `json:"query"`
			Variables json.RawMessage `json:"variables"`
			Operation string          `json:"operationName"`
		}
		if json.Unmarshal([]byte(in.Text), &q) != nil {
			// Not JSON until its variables are filled in.
			return &apiclient.Body{Type: apiclient.BodyJSON, Text: in.Text}
		}
		out := &apiclient.Body{Type: apiclient.BodyGraphQL, Text: q.Query, Operation: q.Operation}
		if vars := strings.TrimSpace(string(q.Variables)); vars != "" && vars != "null" {
			var asText string
			if json.Unmarshal(q.Variables, &asText) == nil {
				vars = asText // older exports keep the variables as text
			} else if f, err := jsonFile("", q.Variables); err == nil {
				vars = strings.TrimSpace(string(f.Data))
			}
			out.Variables = vars
		}
		return out
	case media == "application/json" || strings.HasSuffix(media, "+json"):
		out := &apiclient.Body{Type: apiclient.BodyJSON, Text: in.Text}
		if media != "application/json" {
			out.ContentType = in.MimeType
		}
		return out
	case strings.Contains(media, "xml"):
		out := &apiclient.Body{Type: apiclient.BodyXML, Text: in.Text}
		if media != "application/xml" {
			out.ContentType = in.MimeType
		}
		return out
	}
	out := &apiclient.Body{Type: apiclient.BodyText, Text: in.Text}
	if media != "" && media != "text/plain" {
		out.ContentType = in.MimeType
	}
	return out
}

// ---- writing

func writeInsomnia(b *Bundle) ([]File, error) {
	ref := func(s string) string { return pudimRef.ReplaceAllString(s, "{{ _.$1 }}") }
	pairs := func(in []apiclient.Pair) []obj {
		out := []obj{}
		for _, p := range in {
			item := obj{"name": ref(p.Name), "value": ref(p.Value)}
			if p.Disabled {
				item["disabled"] = true
			}
			out = append(out, item)
		}
		return out
	}
	auth := func(a *apiclient.Auth) obj {
		if a == nil {
			return obj{}
		}
		switch a.Type {
		case apiclient.AuthBearer:
			return obj{"type": "bearer", "token": ref(a.Token)}
		case apiclient.AuthBasic:
			return obj{"type": "basic", "username": ref(a.Username), "password": ref(a.Password)}
		case apiclient.AuthAPIKey:
			addTo := "header"
			if a.In == "query" {
				addTo = "queryParams"
			}
			return obj{"type": "apikey", "key": ref(a.Key), "value": ref(a.Value), "addTo": addTo}
		case apiclient.AuthOAuth2:
			grant := a.Grant
			if grant == "" {
				grant = apiclient.GrantClient
			}
			return obj{"type": "oauth2", "grantType": grant, "accessTokenUrl": ref(a.TokenURL), "authorizationUrl": ref(a.AuthURL),
				"clientId": ref(a.ClientID), "clientSecret": ref(a.ClientSecret), "scope": ref(a.Scope), "audience": ref(a.Audience),
				"username": ref(a.Username), "password": ref(a.Password), "credentialsInBody": a.ClientIn == "body",
				"usePkce": a.Grant == apiclient.GrantCode}
		case apiclient.AuthNone:
			return obj{"type": "none"}
		}
		return obj{}
	}
	const workspace = "wrk_pudim"
	resources := []obj{{"_id": workspace, "_type": "workspace", "parentId": nil, "name": b.Name,
		"description": b.Doc, "scope": "collection"}}

	ids := map[string]string{"": workspace}
	n := 0
	folderID := func(path []string) string {
		key, parent := "", workspace
		for _, part := range path {
			key += "\x00" + part
			id, ok := ids[key]
			if !ok {
				n++
				id = fmt.Sprintf("fld_pudim%04d", n)
				ids[key] = id
				resources = append(resources, obj{"_id": id, "_type": "request_group", "parentId": parent,
					"name": part, "metaSortKey": n})
			}
			parent = id
		}
		return parent
	}
	lost := 0
	for _, f := range b.Folders {
		id := folderID(f.Path)
		for _, res := range resources {
			if res["_id"] == id {
				res["description"] = f.Doc
				if f.Auth != nil && f.Auth.Type != apiclient.AuthInherit {
					res["authentication"] = auth(f.Auth)
				}
			}
		}
	}
	for _, e := range b.Requests {
		r := e.Request
		n++
		// Older Insomnia has no authentication on folders, so what a
		// request inherits is written on the request itself.
		a := r.Auth
		if a == nil || a.Type == apiclient.AuthInherit || a.Type == "" {
			a = b.inherited(e.Folder)
		}
		headers := pairs(r.Headers)
		var cookies []string
		for _, c := range r.Cookies {
			if !c.Disabled {
				cookies = append(cookies, c.Name+"="+c.Value)
			}
		}
		if len(cookies) > 0 {
			headers = append(headers, obj{"name": "Cookie", "value": ref(strings.Join(cookies, "; "))})
		}
		body := obj{}
		if rb := r.Body; rb != nil {
			media := map[string]string{apiclient.BodyJSON: "application/json", apiclient.BodyXML: "application/xml",
				apiclient.BodyText: "text/plain", apiclient.BodyForm: "application/x-www-form-urlencoded",
				apiclient.BodyMultipart: "multipart/form-data", apiclient.BodyFile: "application/octet-stream"}[rb.Type]
			switch rb.Type {
			case apiclient.BodyJSON, apiclient.BodyXML, apiclient.BodyText:
				body = obj{"mimeType": media, "text": ref(rb.Text)}
			case apiclient.BodyGraphQL:
				body = obj{"mimeType": "application/graphql", "text": ref(graphQLJSON(rb))}
			case apiclient.BodyForm:
				body = obj{"mimeType": media, "params": pairs(rb.Form)}
			case apiclient.BodyMultipart:
				params := []obj{}
				for _, p := range rb.Parts {
					item := obj{"name": ref(p.Name), "value": ref(p.Value)}
					if p.File != "" {
						item = obj{"name": ref(p.Name), "type": "file", "fileName": p.File}
					}
					if p.Disabled {
						item["disabled"] = true
					}
					params = append(params, item)
				}
				body = obj{"mimeType": media, "params": params}
			case apiclient.BodyFile:
				body = obj{"mimeType": media, "fileName": rb.File}
			}
			if media != "" && rb.Type != apiclient.BodyMultipart {
				contentType := media
				if rb.ContentType != "" {
					contentType = ref(rb.ContentType)
				}
				headers = append(headers, obj{"name": "Content-Type", "value": contentType})
			}
		}
		if len(r.Tests)+len(r.Extract) > 0 {
			lost++
		}
		resources = append(resources, obj{"_id": fmt.Sprintf("req_pudim%04d", n), "_type": "request",
			"parentId": folderID(e.Folder), "name": r.Name, "description": r.Doc, "method": r.Method,
			"url": ref(r.URL), "headers": headers, "parameters": pairs(r.Params), "body": body,
			"authentication": auth(a), "metaSortKey": n})
	}
	vars := func(m map[string]string) obj {
		out := obj{}
		for k, v := range m {
			out[k] = ref(v)
		}
		return out
	}
	const base = "env_pudim_base"
	resources = append(resources, obj{"_id": base, "_type": "environment", "parentId": workspace,
		"name": "Base Environment", "data": vars(b.Variables)})
	for i, env := range b.Environments {
		data := vars(env.Variables)
		for name := range env.Secrets {
			data[name] = ""
		}
		resources = append(resources, obj{"_id": fmt.Sprintf("env_pudim%04d", i+1), "_type": "environment",
			"parentId": base, "name": env.Name, "data": data, "metaSortKey": i + 1})
	}
	b.counted(lost, "one request's checks and kept values were left out: Insomnia keeps tests elsewhere",
		"the checks and kept values of %d requests were left out: Insomnia keeps tests elsewhere")
	if len(b.Environments) > 0 {
		b.note("secrets are exported by name, with no value")
	}
	f, err := jsonFile(FileName(b.Name)+".insomnia.json", obj{"_type": "export", "__export_format": 4,
		"__export_source": "pudim", "resources": resources})
	return []File{f}, err
}
