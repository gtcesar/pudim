package apiexchange

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/gtcesar/pudim/internal/apiclient"
)

func one(t *testing.T, command string) (*apiclient.Request, []string) {
	t.Helper()
	b, err := Parse([]byte(command), "")
	if err != nil {
		t.Fatalf("%s: %v", command, err)
	}
	if len(b.Requests) != 1 {
		t.Fatalf("%d requests", len(b.Requests))
	}
	return b.Requests[0].Request, b.Notes
}

func TestCurl(t *testing.T) {
	// As a browser copies it.
	r, _ := one(t, `curl 'https://api.example.com/v1/users?page=2' \
  -H 'accept: application/json' \
  -H 'authorization: Bearer abc.def' \
  -H 'content-type: application/json' \
  -b 'sid=1; theme=dark' \
  --data-raw '{"name":"Ana","note":"it'\''s"}' \
  --compressed`)
	if r.Method != "POST" || r.URL != "https://api.example.com/v1/users?page=2" {
		t.Errorf("%s %s", r.Method, r.URL)
	}
	if r.Auth == nil || r.Auth.Type != apiclient.AuthBearer || r.Auth.Token != "abc.def" {
		t.Errorf("auth %+v", r.Auth)
	}
	if len(r.Headers) != 1 || r.Headers[0].Name != "accept" {
		t.Errorf("headers %+v", r.Headers)
	}
	if r.Body == nil || r.Body.Type != apiclient.BodyJSON || r.Body.Text != `{"name":"Ana","note":"it's"}` || r.Body.ContentType != "" {
		t.Errorf("body %+v", r.Body)
	}
	if len(r.Cookies) != 2 || r.Cookies[1].Value != "dark" {
		t.Errorf("cookies %+v", r.Cookies)
	}

	r, _ = one(t, `$ curl -sSL -XPUT -u ana:s3 "http://localhost:8080/a b" -d name=Ana -d 'city=S%C3%A3o+Paulo' -o out.json`)
	if r.Method != "PUT" || r.URL != "http://localhost:8080/a b" || r.Auth.Username != "ana" || r.Auth.Password != "s3" {
		t.Errorf("%+v %+v", r, r.Auth)
	}
	if r.Body.Type != apiclient.BodyForm || len(r.Body.Form) != 2 || r.Body.Form[1].Value != "São Paulo" {
		t.Errorf("form %+v", r.Body)
	}

	r, _ = one(t, `curl --json '{"a":1}' https://x.test/items`)
	if r.Method != "POST" || r.Body.Type != apiclient.BodyJSON || r.Headers[0].Name != "Accept" {
		t.Errorf("--json: %+v", r)
	}
	r, _ = one(t, `curl -G https://x.test/search --data-urlencode 'q=a b' -d limit=5 -I`)
	if r.Method != "HEAD" || r.Body != nil || len(r.Params) != 2 || r.Params[0].Value != "a b" {
		t.Errorf("-G: %+v", r)
	}
	r, notes := one(t, `curl -k -F 'file=@photo.png;type=image/png' -F title=Hi --form-string 'raw=@not' https://x.test/up`)
	if r.Body.Type != apiclient.BodyMultipart || r.Body.Parts[0].File != "photo.png" || r.Body.Parts[2].Value != "@not" || r.Method != "POST" {
		t.Errorf("multipart: %+v", r.Body)
	}
	if len(notes) == 0 || !strings.Contains(strings.Join(notes, " "), "certificate") {
		t.Errorf("notes %q", notes)
	}
	r, _ = one(t, "curl https://x.test/a $'--not-an-option\\n' ; rm -rf /")
	if r.URL != "https://x.test/a" || r.Method != "GET" {
		t.Errorf("%+v", r)
	}
	r, _ = one(t, `curl -d '{"a":1}' https://x.test/raw`)
	if r.Body.Type != apiclient.BodyText || r.Body.ContentType != "application/x-www-form-urlencoded" {
		t.Errorf("data that is not a form: %+v", r.Body)
	}
	for _, bad := range []string{`curl`, `curl 'https://x.test`, `wget https://x.test`} {
		if _, err := Parse([]byte(bad), Curl); err == nil {
			t.Errorf("%q was read", bad)
		}
	}
}

const postmanFile = `{
 "info": {"name": "Shop / API", "schema": "https://schema.getpostman.com/json/collection/v2.1.0/collection.json", "description": "The shop."},
 "auth": {"type": "bearer", "bearer": [{"key": "token", "value": "{{access token}}", "type": "string"}]},
 "variable": [{"key": "base", "value": "https://shop.test"}, {"key": "api_key", "value": "k-123"}],
 "item": [
  {"name": "Users", "description": "People.", "item": [
   {"name": "Get user", "request": {"method": "GET",
     "header": [{"key": "Accept", "value": "application/json"}, {"key": "X-Off", "value": "1", "disabled": true}],
     "url": {"raw": "{{base}}/users/:id?full=true", "host": ["{{base}}"], "path": ["users", ":id"],
       "query": [{"key": "full", "value": "true"}, {"key": "debug", "value": "1", "disabled": true}],
       "variable": [{"key": "id", "value": "42"}]}},
    "event": [{"listen": "test", "script": {"exec": ["pm.test('ok', function () {", "  pm.response.to.have.status(200);", "});"]}},
              {"listen": "prerequest", "script": {"exec": ["console.log(1)"]}}],
    "response": [{"name": "example"}]},
   {"name": "Create user", "request": {"method": "POST", "auth": {"type": "basic", "basic": [{"key": "username", "value": "ana"}, {"key": "password", "value": "pw"}]},
     "header": [{"key": "Content-Type", "value": "application/json"}],
     "body": {"mode": "raw", "raw": "{\"id\": \"{{$guid}}\", \"n\": \"{{$randomInt}}\"}", "options": {"raw": {"language": "json"}}},
     "url": "{{base}}/users"}}
  ]},
  {"name": "Upload", "request": {"method": "POST", "auth": {"type": "oauth2"},
    "body": {"mode": "formdata", "formdata": [{"key": "file", "type": "file", "src": "a.png"}, {"key": "title", "value": "x"}]},
    "url": {"raw": "{{base}}/upload"}}},
  {"name": "Login", "request": {"method": "POST", "auth": {"type": "noauth"},
    "body": {"mode": "urlencoded", "urlencoded": [{"key": "user", "value": "ana"}]}, "url": {"raw": "{{base}}/login"}}},
  {"name": "Odd", "request": {"method": "PROPFIND", "url": "{{base}}/dav"}}
 ]
}`

func TestPostman(t *testing.T) {
	b, err := Parse([]byte(postmanFile), "")
	if err != nil {
		t.Fatal(err)
	}
	if b.Name != "Shop / API" || b.Doc != "The shop." || b.Variables["base"] != "https://shop.test" || b.Variables["id"] != "42" {
		t.Errorf("bundle %+v", b)
	}
	if b.Auth.Token != "{{access_token}}" {
		t.Errorf("the reference was not renamed: %+v", b.Auth)
	}
	if len(b.Requests) != 5 || len(b.Folders) != 1 || b.Folders[0].Doc != "People." {
		t.Fatalf("%d requests, folders %+v", len(b.Requests), b.Folders)
	}
	get := b.Requests[0].Request
	if get.URL != "{{base}}/users/{{id}}" || len(get.Params) != 2 || get.Params[0].Disabled || !get.Params[1].Disabled || !get.Headers[1].Disabled {
		t.Errorf("get %+v", get)
	}
	if len(get.Tests) != 1 || get.Tests[0].Value != "200" {
		t.Errorf("tests %+v", get.Tests)
	}
	create := b.Requests[1].Request
	if create.Auth.Type != apiclient.AuthBasic || create.Body.Type != apiclient.BodyJSON || len(create.Headers) != 0 ||
		!strings.Contains(create.Body.Text, "{{$uuid}}") || !strings.Contains(create.Body.Text, "{{$randomInt}}") {
		t.Errorf("create %+v %+v", create, create.Body)
	}
	if up := b.Requests[2].Request; up.Auth != nil || up.Body.Parts[0].File != "a.png" || up.Body.Parts[1].Value != "x" {
		t.Errorf("upload %+v", up)
	}
	if login := b.Requests[3].Request; login.Auth.Type != apiclient.AuthNone || login.Body.Form[0].Value != "ana" {
		t.Errorf("login %+v", login)
	}
	notes := strings.Join(b.Notes, "\n")
	for _, want := range []string{"one script that runs before", "1 test script", "one authentication of a kind", "one saved example",
		"random values", "access token → access_token", "api_key look like credentials", "one place carries a credential"} {
		if !strings.Contains(notes, want) {
			t.Errorf("no note about %q in:\n%s", want, notes)
		}
	}

	root := t.TempDir()
	store := apiclient.Open(root)
	rep, err := Import(store, b, Options{})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"Shop API/Users/Get user", "Shop API/Users/Create user", "Shop API/Upload", "Shop API/Login"}
	if rep.Collection != "Shop API" || !reflect.DeepEqual(rep.Requests, want) {
		t.Errorf("report %+v", rep)
	}
	if !strings.Contains(strings.Join(rep.Notes, "\n"), "1 request(s) use a method") {
		t.Errorf("notes %q", rep.Notes)
	}
	if f, _ := store.Folder("Shop API/Users"); f.Doc != "People." {
		t.Errorf("folder %+v", f)
	}
	if r, err := store.Request("Shop API/Users/Get user"); err != nil || r.Name != "Get user" || len(r.Tests) != 1 {
		t.Errorf("%+v %v", r, err)
	}
	// Never over what is there.
	if _, err := Import(store, b, Options{}); err == nil {
		t.Error("a second import replaced the collection")
	}
	rep, err = Import(store, b, Options{Merge: true})
	if err != nil || rep.Requests[0] != "Shop API/Users/Get user 2" {
		t.Errorf("merge: %+v %v", rep, err)
	}
	// A failure leaves nothing behind.
	bad := &Bundle{Name: "Half", Requests: []Entry{{Request: &apiclient.Request{Name: "ok", Method: "GET"}},
		{Request: &apiclient.Request{Name: "bad", Method: "GET", Tests: []apiclient.Check{{Source: "nope"}}}}}}
	if _, err := Import(store, bad, Options{}); err == nil {
		t.Error("a bad request was saved")
	}
	if _, err := store.Collection("Half"); err == nil {
		t.Error("half a collection was left")
	}
}

func TestPostmanEnvironmentKeepsSecretsLocal(t *testing.T) {
	b, err := Parse([]byte(`{"name": "Prod", "values": [
	  {"key": "base", "value": "https://shop.test", "enabled": true},
	  {"key": "off", "value": "x", "enabled": false},
	  {"key": "client_secret", "value": "typed-as-default-9911", "type": "default"},
	  {"key": "pin", "value": "marked-secret-5522", "type": "secret"}], "_postman_variable_scope": "environment"}`), "")
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	store := apiclient.Open(root)
	rep, err := Import(store, b, Options{})
	if err != nil || rep.Collection != "" || len(rep.Environments) != 1 || rep.Secrets != 2 {
		t.Fatalf("%+v %v", rep, err)
	}
	env, _ := store.Environment("Prod")
	if len(env.Variables) != 1 || len(env.Secrets) != 2 {
		t.Errorf("environment %+v", env)
	}
	shared, _ := os.ReadFile(filepath.Join(root, ".pudim", "api", "environments", "Prod.json"))
	if strings.Contains(string(shared), "9911") || strings.Contains(string(shared), "5522") {
		t.Errorf("a secret is in the shared file: %s", shared)
	}
	sc, err := store.Scope("", "Prod", nil)
	if err != nil {
		t.Fatal(err)
	}
	if got := sc.Redact("typed-as-default-9911 marked-secret-5522"); strings.Contains(got, "9911") || strings.Contains(got, "5522") {
		t.Errorf("the values were not stored as secrets: %s", got)
	}
	// An environment that exists is left alone.
	rep, _ = Import(store, b, Options{})
	if len(rep.Environments) != 0 || !strings.Contains(strings.Join(rep.Notes, " "), "exists") {
		t.Errorf("%+v", rep)
	}
	// And an export names the secrets without their values.
	store.CreateCollection(apiclient.Collection{Name: "c"})
	for _, format := range Formats {
		files, _, err := Export(store, "c", format)
		if err != nil {
			t.Fatal(format, err)
		}
		for _, f := range files {
			if strings.Contains(string(f.Data), "9911") || strings.Contains(string(f.Data), "5522") {
				t.Errorf("%s exports a secret in %s", format, f.Name)
			}
		}
	}
}

const openAPIFile = `{
 "openapi": "3.0.3",
 "info": {"title": "Pet Store", "description": "Pets."},
 "servers": [{"url": "https://{region}.pets.test/v1/", "variables": {"region": {"default": "eu"}}}],
 "security": [{"key": []}],
 "tags": [{"name": "pets", "description": "Everything about pets."}],
 "paths": {
  "/pets/{petId}": {
   "parameters": [{"$ref": "#/components/parameters/petId"}],
   "get": {"operationId": "getPet", "tags": ["pets"], "security": [],
     "parameters": [{"name": "fields", "in": "query", "schema": {"type": "string", "enum": ["all", "few"]}},
                    {"name": "X-Trace", "in": "header", "required": true, "example": "abc"}],
     "responses": {"200": {"description": "ok"}, "404": {"description": "no"}}},
   "delete": {"summary": "Remove a pet", "responses": {"204": {"description": "gone"}}}
  },
  "/pets": {
   "post": {"summary": "Add a pet", "tags": ["pets"], "security": [{"oauth": ["write"]}],
     "requestBody": {"content": {"application/json": {"schema": {"$ref": "#/components/schemas/Pet"}}}},
     "responses": {"201": {"description": "made"}}}
  },
  "/upload": {
   "post": {"requestBody": {"content": {"multipart/form-data": {"schema": {"type": "object", "required": ["file"],
       "properties": {"file": {"type": "string", "format": "binary"}, "note": {"type": "string"}}}}}},
     "responses": {"default": {"description": "?"}}}
  }
 },
 "components": {
  "parameters": {"petId": {"name": "petId", "in": "path", "required": true, "schema": {"type": "integer", "example": 7}}},
  "securitySchemes": {"key": {"type": "apiKey", "in": "header", "name": "X-API-Key"}, "oauth": {"type": "oauth2"}},
  "schemas": {
   "Pet": {"type": "object", "properties": {
     "id": {"type": "integer", "readOnly": true},
     "name": {"type": "string", "example": "Rex"},
     "born": {"type": "string", "format": "date"},
     "tags": {"type": "array", "items": {"type": "string"}},
     "owner": {"$ref": "#/components/schemas/Owner"}}},
   "Owner": {"allOf": [{"type": "object", "properties": {"name": {"type": "string"}}},
                       {"type": "object", "properties": {"pets": {"type": "array", "items": {"$ref": "#/components/schemas/Pet"}}}}]}
  }
 }
}`

func TestOpenAPI(t *testing.T) {
	b, err := Parse([]byte(openAPIFile), "")
	if err != nil {
		t.Fatal(err)
	}
	if b.Name != "Pet Store" || b.Variables["base"] != "https://eu.pets.test/v1" || b.Variables["petId"] != "7" {
		t.Errorf("%+v", b)
	}
	if b.Auth == nil || b.Auth.Type != apiclient.AuthAPIKey || b.Auth.Key != "X-API-Key" || b.Auth.Value != "{{api_key}}" {
		t.Errorf("auth %+v", b.Auth)
	}
	by := map[string]Entry{}
	for _, e := range b.Requests {
		by[e.Request.Name] = e
	}
	if len(by) != 4 {
		t.Fatalf("requests %v", by)
	}
	get := by["getPet"].Request
	if get.URL != "{{base}}/pets/{{petId}}" || get.Auth.Type != apiclient.AuthNone || get.Tests[0].Value != "200" ||
		get.Params[0].Value != "all" || !get.Params[0].Disabled || get.Headers[0].Value != "abc" || get.Headers[0].Disabled {
		t.Errorf("get %+v", get)
	}
	if e := by["getPet"]; len(e.Folder) != 1 || e.Folder[0] != "pets" || b.Folders[0].Doc != "Everything about pets." {
		t.Errorf("folder %+v %+v", e.Folder, b.Folders)
	}
	if del := by["Remove a pet"]; del.Request.Tests[0].Value != "204" || del.Folder[0] != "pets" || del.Request.Auth != nil {
		t.Errorf("delete %+v", del)
	}
	add := by["Add a pet"].Request
	var body map[string]any
	if err := json.Unmarshal([]byte(add.Body.Text), &body); err != nil {
		t.Fatalf("the body built from the schema is not JSON: %v\n%s", err, add.Body.Text)
	}
	owner, _ := body["owner"].(map[string]any)
	if body["name"] != "Rex" || body["born"] != "2026-01-01" || body["id"] != nil || owner == nil || owner["name"] != "" {
		t.Errorf("body %s", add.Body.Text)
	}
	if add.Auth == nil || add.Auth.Type != apiclient.AuthBearer || add.Auth.Token != "{{token}}" {
		t.Errorf("oauth became %+v", add.Auth)
	}
	up := by["POST upload"]
	if up.Request.Body.Type != apiclient.BodyMultipart || up.Request.Body.Parts[0].Name != "file" || up.Request.Body.Parts[0].File == "" ||
		!up.Request.Body.Parts[1].Disabled || len(up.Request.Tests) != 0 || up.Folder[0] != "upload" {
		t.Errorf("upload %+v %+v", up.Request.Body, up)
	}

	// Swagger 2 says the same things elsewhere.
	b, err = Parse([]byte(`{"swagger": "2.0", "info": {"title": "Old"}, "host": "old.test", "basePath": "/api", "schemes": ["http"],
	  "securityDefinitions": {"b": {"type": "basic"}}, "security": [{"b": []}],
	  "paths": {"/items": {"post": {"consumes": ["application/json"],
	    "parameters": [{"name": "body", "in": "body", "schema": {"type": "object", "properties": {"n": {"type": "integer"}}}}],
	    "responses": {"200": {"description": "ok"}}}}}}`), "")
	if err != nil {
		t.Fatal(err)
	}
	if r := b.Requests[0].Request; b.Variables["base"] != "http://old.test/api" || b.Auth.Type != apiclient.AuthBasic ||
		strings.Join(strings.Fields(r.Body.Text), "") != `{"n":0}` {
		t.Errorf("swagger 2: %+v %+v", b, r.Body)
	}

}

func TestYAML(t *testing.T) {
	b, err := Parse([]byte(`openapi: 3.0.3
info:
  title: Yaml shop
  version: 2026-01-01
servers:
  - url: https://shop.test
x-shared: &paging
  name: page
  in: query
  schema: {type: integer, default: 1}
paths:
  /items/{id}:
    get:
      summary: Show an item
      parameters:
        - {name: id, in: path, required: true, schema: {type: string}}
        - *paging
      responses:
        200:
          description: ok
        "404": {description: no}
    put:
      requestBody:
        content:
          application/json:
            schema:
              type: object
              properties:
                since: {type: string, example: 2026-03-04}
                on: {type: boolean, default: true}
      responses:
        204: {description: done}
`), "")
	if err != nil {
		t.Fatal(err)
	}
	if b.Name != "Yaml shop" || len(b.Requests) != 2 || b.Variables["base"] != "https://shop.test" {
		t.Fatalf("%+v", b)
	}
	get := b.Requests[0].Request
	if get.Name != "Show an item" || get.URL != "{{base}}/items/{{id}}" || get.Params[0].Name != "page" || get.Params[0].Value != "1" ||
		len(get.Tests) != 1 || get.Tests[0].Value != "200" {
		t.Errorf("get %+v", get)
	}
	if put := b.Requests[1].Request; strings.Join(strings.Fields(put.Body.Text), "") != `{"on":true,"since":"2026-03-04"}` || put.Tests[0].Value != "204" {
		t.Errorf("put %+v %s", put, put.Body.Text)
	}

	b, err = Parse([]byte(`type: collection.insomnia.rest/5.0
name: Five
meta:
  id: wrk_1
  description: The fifth.
collection:
  - name: Group
    meta: {id: fld_1, sortKey: -2}
    children:
      - url: "{{ _.base }}/b"
        name: Second
        meta: {id: req_2, sortKey: -1}
        method: GET
      - url: "{{ _.base }}/a"
        name: First
        meta: {id: req_1, sortKey: -5}
        method: POST
        body:
          mimeType: application/json
          text: |-
            {"a": "{{ _.term }}"}
        headers:
          - {name: Content-Type, value: application/json}
        parameters:
          - {name: q, value: x, disabled: true}
        authentication: {type: bearer, token: "{{ _.token }}"}
        scripts:
          afterResponse: console.log(1)
  - name: Empty
    meta: {id: fld_2, sortKey: -1}
  - url: grpc.test:443
    name: Stream
    meta: {id: greq_1}
environments:
  name: Base Environment
  data: {base: "http://localhost:3000"}
  subEnvironments:
    - name: Staging
      data: {term: x, token: tok-five-8855}
`), "")
	if err != nil {
		t.Fatal(err)
	}
	if b.Name != "Five" || b.Doc != "The fifth." || len(b.Requests) != 2 || len(b.Folders) != 2 || b.Variables["base"] != "http://localhost:3000" {
		t.Fatalf("%+v", b)
	}
	first := b.Requests[0].Request
	if first.Name != "First" || first.URL != "{{base}}/a" || first.Body.Text != `{"a": "{{term}}"}` || first.Auth.Token != "{{token}}" ||
		len(first.Headers) != 0 || !first.Params[0].Disabled || b.Requests[0].Folder[0] != "Group" {
		t.Errorf("first %+v %+v", first, first.Body)
	}
	if len(b.Environments) != 1 || b.Environments[0].Name != "Staging" || b.Environments[0].Variables["token"] != "tok-five-8855" {
		t.Errorf("environments %+v", b.Environments)
	}
	notes := strings.Join(b.Notes, "\n")
	for _, want := range []string{"one request has scripts", "not a request"} {
		if !strings.Contains(notes, want) {
			t.Errorf("no note about %q in:\n%s", want, notes)
		}
	}

	for name, bad := range map[string]string{
		"a list":          "- a\n- b\n",
		"plain text":      "hello there",
		"broken YAML":     "a: [1, 2\nb: {",
		"another thing":   "kind: Deployment\nmetadata:\n  name: x\n",
		"a bomb of alias": "a: &a [x,x,x,x,x,x,x,x,x]\nb: &b [*a,*a,*a,*a,*a,*a,*a,*a,*a]\nc: &c [*b,*b,*b,*b,*b,*b,*b,*b,*b]\nd: &d [*c,*c,*c,*c,*c,*c,*c,*c,*c]\ne: &e [*d,*d,*d,*d,*d,*d,*d,*d,*d]\nf: &f [*e,*e,*e,*e,*e,*e,*e,*e,*e]\ng: &g [*f,*f,*f,*f,*f,*f,*f,*f,*f]\nh: [*g,*g,*g,*g,*g,*g,*g,*g,*g]\n",
	} {
		if _, err := Parse([]byte(bad), ""); err == nil {
			t.Errorf("%s was read as a collection", name)
		}
	}
}

const insomniaFile = `{"_type": "export", "__export_format": 4, "resources": [
 {"_id": "req_2", "_type": "request", "parentId": "fld_1", "name": "Second", "metaSortKey": 20, "method": "GET", "url": "{{ _.base }}/b"},
 {"_id": "req_1", "_type": "request", "parentId": "fld_1", "name": "First", "metaSortKey": 10, "method": "POST",
  "url": "{{ _.base }}/a", "headers": [{"name": "Content-Type", "value": "application/json"}, {"name": "X-Id", "value": "{% uuid 'v4' %}"}],
  "parameters": [{"name": "q", "value": "{{ _.term }}", "disabled": true}],
  "body": {"mimeType": "application/json", "text": "{\"a\": \"{{ _.term }}\"}"},
  "authentication": {"type": "bearer", "token": "{{ _.token }}"}},
 {"_id": "fld_1", "_type": "request_group", "parentId": "wrk_1", "name": "Group"},
 {"_id": "wrk_1", "_type": "workspace", "parentId": null, "name": "Insomnia thing"},
 {"_id": "env_0", "_type": "environment", "parentId": "wrk_1", "name": "Base", "data": {"base": "http://localhost:3000", "nested": {"a": 1}}},
 {"_id": "env_1", "_type": "environment", "parentId": "env_0", "name": "Staging", "data": {"term": "x", "token": "tok-stg-1234"}},
 {"_id": "jar_1", "_type": "cookie_jar", "parentId": "wrk_1"},
 {"_id": "grpc_1", "_type": "grpc_request", "parentId": "wrk_1", "name": "g"}
]}`

func TestInsomnia(t *testing.T) {
	b, err := Parse([]byte(insomniaFile), "")
	if err != nil {
		t.Fatal(err)
	}
	if b.Name != "Insomnia thing" || b.Variables["base"] != "http://localhost:3000" || len(b.Requests) != 2 {
		t.Fatalf("%+v", b)
	}
	first := b.Requests[0].Request
	if first.Name != "First" || first.URL != "{{base}}/a" || first.Auth.Token != "{{token}}" || first.Body.Text != `{"a": "{{term}}"}` ||
		len(first.Headers) != 1 || !first.Params[0].Disabled || first.Params[0].Value != "{{term}}" || b.Requests[0].Folder[0] != "Group" {
		t.Errorf("first %+v %+v", first, first.Body)
	}
	notes := strings.Join(b.Notes, "\n")
	for _, want := range []string{"one template tag", "object or a list", "not a request"} {
		if !strings.Contains(notes, want) {
			t.Errorf("no note about %q in:\n%s", want, notes)
		}
	}
	root := t.TempDir()
	store := apiclient.Open(root)
	rep, err := Import(store, b, Options{Collection: "ins"})
	if err != nil || rep.Secrets != 1 || rep.Environments[0] != "Staging" {
		t.Fatalf("%+v %v", rep, err)
	}
	shared, _ := os.ReadFile(filepath.Join(root, ".pudim", "api", "environments", "Staging.json"))
	if strings.Contains(string(shared), "tok-stg-1234") || !strings.Contains(string(shared), `"term"`) {
		t.Errorf("shared file: %s", shared)
	}
}

func write(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestBruno(t *testing.T) {
	dir := t.TempDir()
	write(t, filepath.Join(dir, "bruno.json"), `{"version": "1", "name": "Bru shop", "type": "collection"}`)
	write(t, filepath.Join(dir, "collection.bru"), "auth {\n  mode: bearer\n}\n\nauth:bearer {\n  token: {{token}}\n}\n\ndocs {\n  The shop.\n}\n")
	write(t, filepath.Join(dir, "users", "folder.bru"), "meta {\n  name: users\n}\n\ndocs {\n  People.\n}\n")
	write(t, filepath.Join(dir, "users", "Create.bru"), `meta {
  name: Create user
  type: http
  seq: 2
}

post {
  url: {{base}}/users/:org?notify=true
  body: json
  auth: basic
}

params:query {
  notify: true
  ~debug: 1
}

params:path {
  org: acme
}

headers {
  X-Trace: a:b
  ~X-Off: 1
}

auth:basic {
  username: ana
  password: {{password}}
}

body:json {
  {
    "name": "Ana",
    "tags": ["a"]
  }
}

body:text {
  not this one
}

assert {
  res.status: eq 201
  res.body.user.id: isDefined
  res.headers.content-type: contains json
  res.responseTime: lt 500
  ~res.body.name: eq "Ana"
  res.body.tags: length 1
}

script:post-response {
  bru.setVar("id", res.body.id);
}

docs {
  Makes a user.
}
`)
	write(t, filepath.Join(dir, "users", "List.bru"), "meta {\n  name: List users\n  type: http\n  seq: 1\n}\n\nget {\n  url: {{base}}/users\n  body: none\n  auth: inherit\n}\n")
	write(t, filepath.Join(dir, "ws.bru"), "meta {\n  name: socket\n  type: ws\n}\n")
	write(t, filepath.Join(dir, "environments", "Local.bru"), "vars {\n  base: http://localhost:8080\n  ~off: 1\n}\nvars:secret [\n  token,\n  password\n]\n")
	write(t, filepath.Join(dir, "node_modules", "x", "y.bru"), "get {\n  url: http://no\n}\n")

	b, err := Read(dir, "")
	if err != nil {
		t.Fatal(err)
	}
	if b.Name != "Bru shop" || b.Doc != "The shop." || b.Auth.Token != "{{token}}" || len(b.Requests) != 2 || b.Variables["org"] != "acme" {
		t.Fatalf("%+v", b)
	}
	if b.Requests[0].Request.Name != "List users" || b.Requests[0].Request.Body != nil || b.Requests[0].Request.Auth != nil {
		t.Errorf("order or list: %+v", b.Requests[0].Request)
	}
	r := b.Requests[1].Request
	if r.Method != "POST" || r.URL != "{{base}}/users/{{org}}" || len(r.Params) != 2 || !r.Params[1].Disabled ||
		r.Headers[0].Value != "a:b" || !r.Headers[1].Disabled || r.Auth.Password != "{{password}}" || r.Doc != "Makes a user." {
		t.Errorf("create %+v", r)
	}
	if r.Body.Type != apiclient.BodyJSON || r.Body.Text != "{\n  \"name\": \"Ana\",\n  \"tags\": [\"a\"]\n}" {
		t.Errorf("body %q", r.Body.Text)
	}
	want := []apiclient.Check{
		{Source: "status", Op: "equals", Value: "201"},
		{Source: "json", Target: "user.id", Op: "exists"},
		{Source: "header", Target: "content-type", Op: "contains", Value: "json"},
		{Source: "time", Op: "lessThan", Value: "500"},
		{Source: "json", Target: "name", Op: "equals", Value: "Ana", Disabled: true},
	}
	if !reflect.DeepEqual(r.Tests, want) {
		t.Errorf("checks %+v", r.Tests)
	}
	env := b.Environments[0]
	if env.Name != "Local" || len(env.Variables) != 1 || len(env.Secrets) != 2 {
		t.Errorf("environment %+v", env)
	}
	notes := strings.Join(b.Notes, "\n")
	for _, want := range []string{"one script was left out", "one assertion", "not an HTTP request"} {
		if !strings.Contains(notes, want) {
			t.Errorf("no note about %q in:\n%s", want, notes)
		}
	}
	if _, err := Read(filepath.Join(dir, "users", "List.bru"), ""); err == nil {
		t.Error("one .bru file passed for a collection")
	}
}

// shop is a collection with a bit of everything, for the round trips.
func shop(t *testing.T) *apiclient.Store {
	t.Helper()
	store := apiclient.Open(t.TempDir())
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(store.CreateCollection(apiclient.Collection{Name: "shop", Doc: "The shop.", Variables: map[string]string{"base": "https://shop.test"},
		Auth: &apiclient.Auth{Type: apiclient.AuthBearer, Token: "{{token}}"}}))
	must(store.SaveFolder("shop/users", apiclient.Folder{Doc: "People.", Auth: &apiclient.Auth{Type: apiclient.AuthAPIKey, Key: "X-Key", Value: "{{key}}"}}))
	must(store.SaveRequest("shop/users/create", &apiclient.Request{Method: "POST", URL: "{{base}}/users", Doc: "Makes a user.",
		Headers: []apiclient.Pair{{Name: "X-Trace", Value: "{{trace}}"}, {Name: "X-Off", Value: "1", Disabled: true}},
		Body:    &apiclient.Body{Type: apiclient.BodyJSON, Text: "{\n  \"name\": \"Ana\"\n}"},
		Tests: []apiclient.Check{{Source: apiclient.SourceStatus, Op: apiclient.OpEquals, Value: "201"},
			{Source: apiclient.SourceJSON, Target: "user.id", Op: apiclient.OpExists}},
		Extract: []apiclient.Extract{{Variable: "id", Source: apiclient.SourceJSON, Target: "user.id"}}}))
	must(store.SaveRequest("shop/users/show", &apiclient.Request{Method: "GET", URL: "{{base}}/users/{{id}}",
		Params: []apiclient.Pair{{Name: "full", Value: "true"}, {Name: "debug", Value: "1", Disabled: true}},
		Auth:   &apiclient.Auth{Type: apiclient.AuthBasic, Username: "ana", Password: "{{password}}"}}))
	must(store.SaveRequest("shop/login", &apiclient.Request{Method: "POST", URL: "{{base}}/login", Auth: &apiclient.Auth{Type: apiclient.AuthNone},
		Body: &apiclient.Body{Type: apiclient.BodyForm, Form: []apiclient.Pair{{Name: "user", Value: "ana"}, {Name: "pw", Value: "{{password}}"}}}}))
	must(store.SaveRequest("shop/upload", &apiclient.Request{Method: "PUT", URL: "{{base}}/files",
		Body: &apiclient.Body{Type: apiclient.BodyMultipart, Parts: []apiclient.Part{{Name: "file", File: "a.png"}, {Name: "title", Value: "x"}}}}))
	must(store.SaveEnvironment(apiclient.Environment{Name: "Local", Protected: true, Variables: map[string]string{"trace": "t1"}, Secrets: []string{"token", "password"}}))
	must(store.SetSecret("Local", "token", "the-real-token-7733"))
	return store
}

func TestRoundTrips(t *testing.T) {
	store := shop(t)
	original, err := Load(store, "shop")
	if err != nil {
		t.Fatal(err)
	}
	for _, format := range []string{Pudim, Postman, Insomnia, Bruno} {
		t.Run(format, func(t *testing.T) {
			files, notes, err := Export(store, "shop", format)
			if err != nil {
				t.Fatal(err)
			}
			out := filepath.Join(t.TempDir(), "out")
			if err := Save(files, out); err != nil {
				t.Fatal(err)
			}
			for _, f := range files {
				if strings.Contains(string(f.Data), "7733") {
					t.Fatalf("%s holds the secret's value", f.Name)
				}
			}
			from := out
			if format == Postman {
				from = filepath.Join(out, files[0].Name)
			}
			back, err := Read(from, "")
			if err != nil {
				t.Fatalf("%v (notes %q)", err, notes)
			}
			if back.Name != "shop" || back.Doc != "The shop." || len(back.Requests) != len(original.Requests) {
				t.Fatalf("%s %q, %d requests", back.Name, back.Doc, len(back.Requests))
			}
			// Insomnia has no authentication on a workspace.
			if (format != Insomnia && !reflect.DeepEqual(back.Auth, original.Auth)) || back.Variables["base"] != "https://shop.test" {
				t.Errorf("collection: %+v %v", back.Auth, back.Variables)
			}
			by := map[string]Entry{}
			for _, e := range back.Requests {
				by[strings.Join(e.Folder, "/")+"/"+e.Request.Name] = e
			}
			for _, e := range original.Requests {
				want := e.Request
				got, ok := by[strings.Join(e.Folder, "/")+"/"+want.Name]
				if !ok {
					t.Errorf("%s is missing; have %v", want.Name, by)
					continue
				}
				g := got.Request
				if g.Method != want.Method || g.URL != want.URL || g.Doc != want.Doc {
					t.Errorf("%s: %s %s %q", want.Name, g.Method, g.URL, g.Doc)
				}
				if !reflect.DeepEqual(g.Headers, want.Headers) || !reflect.DeepEqual(g.Params, want.Params) {
					t.Errorf("%s: headers %+v params %+v", want.Name, g.Headers, g.Params)
				}
				if !reflect.DeepEqual(g.Body, want.Body) {
					t.Errorf("%s: body %+v, want %+v", want.Name, g.Body, want.Body)
				}
				// Insomnia has the inherited authentication written on
				// each request; the others keep it where it was.
				if format != Insomnia && !reflect.DeepEqual(g.Auth, want.Auth) {
					t.Errorf("%s: auth %+v, want %+v", want.Name, g.Auth, want.Auth)
				}
				switch format {
				case Pudim:
					if !reflect.DeepEqual(g.Tests, want.Tests) || !reflect.DeepEqual(g.Extract, want.Extract) {
						t.Errorf("%s: tests %+v extract %+v", want.Name, g.Tests, g.Extract)
					}
				case Bruno:
					if !reflect.DeepEqual(g.Tests, want.Tests) {
						t.Errorf("%s: tests %+v", want.Name, g.Tests)
					}
				case Postman:
					if len(want.Tests) > 0 && (len(g.Tests) != 1 || g.Tests[0].Value != "201") {
						t.Errorf("%s: tests %+v", want.Name, g.Tests)
					}
				}
			}
			if format != Postman {
				if len(back.Environments) != 1 || back.Environments[0].Variables["trace"] != "t1" {
					t.Fatalf("environments %+v", back.Environments)
				}
			}
			if format == Pudim && (!back.Environments[0].Protected || len(back.Environments[0].Secrets) != 2) {
				t.Errorf("environment %+v", back.Environments[0])
			}
			// And it goes back into a store.
			other := apiclient.Open(t.TempDir())
			if _, err := Import(other, back, Options{}); err != nil {
				t.Fatal(err)
			}
			if ids, _ := other.RequestIDs("shop"); len(ids) != 4 {
				t.Errorf("ids %v", ids)
			}
		})
	}
}

func TestExportOpenAPIAndCurl(t *testing.T) {
	store := shop(t)
	files, notes, err := Export(store, "shop", OpenAPI)
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(files[0].Data, &doc); err != nil {
		t.Fatal(err)
	}
	paths := doc["paths"].(map[string]any)
	if len(paths) != 4 || paths["/users/{id}"] == nil || doc["servers"].([]any)[0].(map[string]any)["url"] != "https://shop.test" {
		t.Errorf("paths %v", paths)
	}
	post := paths["/users"].(map[string]any)["post"].(map[string]any)
	if post["responses"].(map[string]any)["201"] == nil || post["tags"].([]any)[0] != "users" {
		t.Errorf("post %v", post)
	}
	if len(notes) == 0 {
		t.Error("no note about what a description built from requests is")
	}
	// What was written reads back as the same operations.
	back, err := Parse(files[0].Data, "")
	if err != nil || len(back.Requests) != 4 || back.Variables["base"] != "https://shop.test" || back.Auth.Type != apiclient.AuthBearer {
		t.Fatalf("%+v %v", back, err)
	}

	files, _, err = Export(store, "shop", Curl)
	if err != nil {
		t.Fatal(err)
	}
	script := string(files[0].Data)
	for _, want := range []string{"curl --request POST \\\n  '{{base}}/login'", "--data-urlencode 'pw={{password}}'",
		"--header 'X-Key: {{key}}'", "--user 'ana:{{password}}'", "'{{base}}/users/{{id}}?full=true'", "--form 'file=@a.png'",
		"--header 'Authorization: Bearer {{token}}'"} {
		if !strings.Contains(script, want) {
			t.Errorf("no %q in:\n%s", want, script)
		}
	}
	// Each command reads back as the request it was written from.
	show := script[strings.Index(script, "# users / show\n")+len("# users / show\n"):]
	r, _ := one(t, show[:strings.Index(show, "\n\n")])
	if r.Method != "GET" || r.URL != "{{base}}/users/{{id}}?full=true" || r.Auth.Password != "{{password}}" {
		t.Errorf("read back: %+v %+v", r, r.Auth)
	}
}

func TestNamesAndSave(t *testing.T) {
	for in, want := range map[string]string{"GET /users/{id}": "GET users id", "  ..hidden": "hidden", "collection": "collection 1",
		"a.json": "a json", "": "unnamed", "çã/é": "çã é", "///": "unnamed"} {
		if got := FileName(in); got != want || apiclient.CheckID(got) != nil {
			t.Errorf("FileName(%q) = %q, want %q (valid: %v)", in, got, want, apiclient.CheckID(got))
		}
	}
	for in, want := range map[string]string{"access token": "access_token", "ok-name.x": "ok-name.x", "9lives": "v_9lives", "$uuid": "$uuid", "  ": "value"} {
		if got := VarName(in); got != want {
			t.Errorf("VarName(%q) = %q, want %q", in, got, want)
		}
	}
	dir := filepath.Join(t.TempDir(), "x")
	if err := Save([]File{{Name: "../escape.txt", Data: []byte("x")}, {Name: "ok.txt"}}, dir); err == nil {
		t.Error("a file was written outside the folder")
	}
	write(t, filepath.Join(dir, "there.txt"), "x")
	if err := Save([]File{{Name: "a/b.txt"}, {Name: "c.txt"}}, dir); err == nil {
		t.Error("an export was mixed with what was in the folder")
	}
	for _, text := range []string{`{"a": 1}`, `[1]`, ``, `hello`} {
		if _, err := Detect([]byte(text)); err == nil {
			t.Errorf("%q was taken for a collection", text)
		}
	}
}

// OAuth 2.0 settings and GraphQL bodies survive the formats that have
// words for them, and are read from the others' own.
func TestOAuthAndGraphQLAcrossFormats(t *testing.T) {
	store := apiclient.Open(t.TempDir())
	auth := &apiclient.Auth{Type: apiclient.AuthOAuth2, Grant: apiclient.GrantCode, TokenURL: "{{base}}/oauth/token",
		AuthURL: "{{base}}/oauth/authorize", ClientID: "{{client_id}}", ClientSecret: "{{client_secret}}", Scope: "read write", ClientIn: "body"}
	if err := store.CreateCollection(apiclient.Collection{Name: "graph", Auth: auth, Variables: map[string]string{"base": "https://g.test"}}); err != nil {
		t.Fatal(err)
	}
	body := &apiclient.Body{Type: apiclient.BodyGraphQL, Text: "query Item($id: ID!) {\n  item(id: $id) { name }\n}", Variables: "{\n  \"id\": \"{{item}}\"\n}"}
	if err := store.SaveRequest("graph/item", &apiclient.Request{Method: "POST", URL: "{{base}}/graphql", Body: body,
		Auth: &apiclient.Auth{Type: apiclient.AuthOAuth2, Grant: apiclient.GrantPassword, TokenURL: "https://id.test/token", ClientID: "app",
			Username: "{{user}}", Password: "{{password}}"}}); err != nil {
		t.Fatal(err)
	}
	for _, format := range []string{Pudim, Postman, Insomnia, Bruno} {
		files, _, err := Export(store, "graph", format)
		if err != nil {
			t.Fatal(format, err)
		}
		out := filepath.Join(t.TempDir(), "out")
		if err := Save(files, out); err != nil {
			t.Fatal(err)
		}
		back, err := Read(out, "")
		if err != nil {
			t.Fatal(format, err)
		}
		if len(back.Requests) != 1 {
			t.Fatalf("%s: %d requests", format, len(back.Requests))
		}
		r := back.Requests[0].Request
		if r.Body == nil || r.Body.Type != apiclient.BodyGraphQL || r.Body.Text != body.Text ||
			strings.Join(strings.Fields(r.Body.Variables), "") != `{"id":"{{item}}"}` {
			t.Errorf("%s: body %+v", format, r.Body)
		}
		if a := r.Auth; a == nil || a.Type != apiclient.AuthOAuth2 || a.Grant != apiclient.GrantPassword || a.TokenURL != "https://id.test/token" ||
			a.ClientID != "app" || a.Username != "{{user}}" || a.Password != "{{password}}" || a.AuthURL != "" {
			t.Errorf("%s: request auth %+v", format, a)
		}
		// Insomnia has no authentication on a workspace.
		if format != Insomnia && !reflect.DeepEqual(back.Auth, auth) {
			t.Errorf("%s: collection auth %+v", format, back.Auth)
		}
		if strings.Contains(strings.Join(back.Notes, "\n"), "left out") {
			t.Errorf("%s: %v", format, back.Notes)
		}
	}

	files, _, err := Export(store, "graph", Curl)
	if err != nil || !strings.Contains(string(files[0].Data), "Bearer {{oauth_token}}") || !strings.Contains(string(files[0].Data), `"variables": {`) {
		t.Errorf("curl: %v\n%s", err, files[0].Data)
	}
	files, _, err = Export(store, "graph", OpenAPI)
	if err != nil || !strings.Contains(string(files[0].Data), `"authorizationCode"`) || !strings.Contains(string(files[0].Data), `"tokenUrl": "{{base}}/oauth/token"`) {
		t.Errorf("openapi: %v\n%s", err, files[0].Data)
	}

	// What the others write themselves.
	b, err := Parse([]byte(`{"openapi": "3.0.0", "info": {"title": "O"}, "servers": [{"url": "https://o.test"}],
	  "components": {"securitySchemes": {
	    "implicitOnly": {"type": "oauth2", "flows": {"implicit": {"authorizationUrl": "https://o.test/a", "scopes": {}}}},
	    "app": {"type": "oauth2", "flows": {"implicit": {"authorizationUrl": "https://o.test/a", "scopes": {}},
	      "clientCredentials": {"tokenUrl": "/token", "scopes": {"b": "", "a": ""}}}}}},
	  "security": [{"app": []}],
	  "paths": {"/x": {"get": {"responses": {"200": {"description": "ok"}}},
	            "post": {"security": [{"implicitOnly": []}], "responses": {"200": {"description": "ok"}}}}}}`), "")
	if err != nil {
		t.Fatal(err)
	}
	if a := b.Auth; a == nil || a.Type != apiclient.AuthOAuth2 || a.Grant != apiclient.GrantClient || a.TokenURL != "{{base}}/token" ||
		a.Scope != "a b" || a.ClientSecret != "{{client_secret}}" || a.Username != "" {
		t.Errorf("openapi auth %+v", b.Auth)
	}
	for _, e := range b.Requests {
		if e.Request.Method == "POST" && (e.Request.Auth == nil || e.Request.Auth.Type != apiclient.AuthBearer) {
			t.Errorf("implicit only: %+v", e.Request.Auth)
		}
	}

	b, err = Parse([]byte(`{"info": {"name": "P", "schema": "https://schema.getpostman.com/json/collection/v2.1.0/collection.json"},
	  "auth": {"type": "oauth2", "oauth2": [{"key": "grant_type", "value": "implicit"}, {"key": "authUrl", "value": "https://p.test/a"}]},
	  "item": [{"name": "Q", "request": {"method": "POST", "url": "https://p.test/graphql",
	    "auth": {"type": "oauth2", "oauth2": [{"key": "grant_type", "value": "client_credentials"}, {"key": "accessTokenUrl", "value": "https://p.test/t"},
	      {"key": "clientId", "value": "id"}, {"key": "clientSecret", "value": "written-in-the-open"}, {"key": "authUrl", "value": "https://p.test/a"}]},
	    "body": {"mode": "graphql", "graphql": {"query": "{ me { id } }", "variables": "{\"a\": 1}"}}}}]}`), "")
	if err != nil {
		t.Fatal(err)
	}
	r := b.Requests[0].Request
	if b.Auth != nil || r.Auth.Grant != apiclient.GrantClient || r.Auth.AuthURL != "" || r.Body.Type != apiclient.BodyGraphQL || r.Body.Variables != `{"a": 1}` {
		t.Errorf("postman %+v %+v %+v", b.Auth, r.Auth, r.Body)
	}
	notes := strings.Join(b.Notes, "\n")
	for _, want := range []string{"implicit grant", "credential written"} {
		if !strings.Contains(notes, want) {
			t.Errorf("no note about %q in:\n%s", want, notes)
		}
	}
}

func TestWebSocketRequestsAcrossFormats(t *testing.T) {
	store := apiclient.Open(t.TempDir())
	if err := store.CreateCollection(apiclient.Collection{Name: "chat"}); err != nil {
		t.Fatal(err)
	}
	for id, r := range map[string]*apiclient.Request{
		"chat/room": {Method: "GET", URL: "wss://chat.test/room", Messages: []apiclient.Pair{{Name: "hello", Value: `{"join": 1}`}}, MaxEvents: 2},
		"chat/ping": {Method: "GET", URL: "https://chat.test/ping"},
	} {
		if err := store.SaveRequest(id, r); err != nil {
			t.Fatal(err)
		}
	}
	// Pudim's own format keeps everything; the others have no place for it.
	files, notes, err := Export(store, "chat", Pudim)
	if err != nil || len(notes) != 0 {
		t.Fatal(err, notes)
	}
	back, err := Parse(files[0].Data, "")
	if err != nil || len(back.Requests) != 2 {
		t.Fatalf("%v %+v", err, back)
	}
	for _, e := range back.Requests {
		if e.Request.Name == "room" && (len(e.Request.Messages) != 1 || e.Request.Messages[0].Value != `{"join": 1}` || e.Request.MaxEvents != 2) {
			t.Errorf("room %+v", e.Request)
		}
	}
	for _, format := range []string{Postman, OpenAPI, Insomnia, Bruno, Curl} {
		files, notes, err := Export(store, "chat", format)
		if err != nil || !strings.Contains(strings.Join(notes, "\n"), "one WebSocket request was left out") {
			t.Errorf("%s: %v %v", format, err, notes)
		}
		for _, f := range files {
			if strings.Contains(string(f.Data), "wss://") {
				t.Errorf("%s: %s holds the WebSocket", format, f.Name)
			}
		}
	}

	b, err := Parse([]byte(`{"_type": "export", "__export_format": 4, "resources": [
	  {"_id": "wrk", "_type": "workspace", "name": "W"},
	  {"_id": "ws1", "_type": "websocket_request", "parentId": "wrk", "name": "Feed", "url": "{{ _.ws }}/feed",
	   "headers": [{"name": "X-Key", "value": "{{ _.key }}"}], "authentication": {"type": "bearer", "token": "{{ _.token }}"}},
	  {"_id": "p1", "_type": "websocket_payload", "parentId": "ws1", "name": "hi", "value": "{}"}]}`), "")
	if err != nil || len(b.Requests) != 1 {
		t.Fatalf("%v %+v", err, b)
	}
	r := b.Requests[0].Request
	if r.URL != "{{ws}}/feed" || r.Headers[0].Value != "{{key}}" || r.Auth.Token != "{{token}}" || !strings.Contains(strings.Join(b.Notes, "\n"), "saved WebSocket message") {
		t.Errorf("%+v %v", r, b.Notes)
	}
	b, err = Parse([]byte("type: collection.insomnia.rest/5.0\nname: Five\ncollection:\n  - url: wss://five.test/s\n    name: Socket\n    meta: {id: ws_1}\n"), "")
	if err != nil || len(b.Requests) != 1 || b.Requests[0].Request.URL != "wss://five.test/s" {
		t.Errorf("%v %+v", err, b)
	}
}

func TestImportDoesNotWriteOverAnEnvironmentItCouldNotRead(t *testing.T) {
	b, err := Parse([]byte(`{"name": "Prod", "values": [{"key": "base", "value": "https://other.test", "enabled": true}],
	  "_postman_variable_scope": "environment"}`), "")
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	store := apiclient.Open(root)
	file := filepath.Join(root, ".pudim", "api", "environments", "Prod.json")
	os.MkdirAll(filepath.Dir(file), 0o755)
	// It is there, but cut short: reading it fails, and not because it
	// does not exist.
	damaged := `{"name": "Prod", "variables": {"base": "https://mine.te`
	os.WriteFile(file, []byte(damaged), 0o644)

	if _, err := Import(store, b, Options{}); err == nil || errors.Is(err, apiclient.ErrNotFound) {
		t.Fatalf("Import = %v, want the reading error", err)
	}
	if data, _ := os.ReadFile(file); string(data) != damaged {
		t.Errorf("the environment was written over: %s", data)
	}
}
