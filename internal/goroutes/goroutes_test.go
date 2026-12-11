package goroutes

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gtcesar/pudim/internal/apiclient"
)

func project(t *testing.T, files map[string]string) string {
	t.Helper()
	root := t.TempDir()
	for name, text := range files {
		p := filepath.Join(root, name)
		os.MkdirAll(filepath.Dir(p), 0o755)
		if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func lines(res *Result) string {
	var out []string
	for _, r := range res.Routes {
		out = append(out, fmt.Sprintf("%s %s -> %s", r.Method, r.Path, r.Handler))
	}
	return strings.Join(out, "\n")
}

func TestDiscover(t *testing.T) {
	root := project(t, map[string]string{
		"go.mod": "module example.com/shop\n\ngo 1.22\n",
		"main.go": `package main

import (
	"net/http"

	"example.com/shop/internal/users"
)

const apiPrefix = "/api"

type createOrder struct {
	Customer string   ` + "`json:\"customer\"`" + `
	Items    []item   ` + "`json:\"items\"`" + `
	Paid     bool     ` + "`json:\"paid,omitempty\"`" + `
	Total    float64
	secret   string
	Skip     string   ` + "`json:\"-\"`" + `
}

type item struct {
	SKU string ` + "`json:\"sku\"`" + `
	Qty int    ` + "`json:\"qty\"`" + `
}

func main() {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /health", health)
	mux.HandleFunc("POST "+apiPrefix+"/orders", orders)
	mux.Handle("/static/", http.FileServer(http.Dir("static")))
	mux.HandleFunc("example.com/host/{id}", func(w http.ResponseWriter, r *http.Request) {})

	r := newRouter()
	r.Get("/ping", health)
	api := r.Group(apiPrefix)
	api.Use(nil)
	api.GET("/items/:id", auth(health))
	v1 := api.Group("/v1")
	v1.DELETE("/items/:id", health)
	r.Route("/admin", func(r Router) {
		r.Post("/reset", health)
		r.With(nil).Group(func(r Router) {
			r.Put("/flags/{name}", health)
		})
	})
	users.Register(v1)
	g := r.PathPrefix("/g").Subrouter()
	g.HandleFunc("/things", health).Methods("GET", http.MethodPost)
	r.Method("PATCH", "/m", health)
	r.Handle(http.MethodOptions, "/o", health)

	// None of these is a route.
	http.Get("http://example.com/x")
	cache.Get("/key")
	cache.Put(ctx, "/key", "value")
	store.Get("key", fallback)
	r.Get(dynamic(), health)

	srv := &http.Server{Addr: ":8080", Handler: mux}
	srv.ListenAndServe()
	http.ListenAndServe("localhost:9090", nil)
}

func health(w http.ResponseWriter, r *http.Request) {}

func orders(w http.ResponseWriter, r *http.Request) {
	page := r.URL.Query().Get("page")
	_ = page
	var in createOrder
	json.NewDecoder(r.Body).Decode(&in)
}
`,
		"internal/users/users.go": `package users

type Service struct{}

func Register(g Group) {
	g.GET("/users", list)
	h := &Service{}
	g.POST("/users", h.Create)
	g.PUT("/users/:id", update)
}

func list(c Context) {
	c.Query("q")
	c.DefaultQuery("limit", "10")
}

func update(c Context) {
	form, err := c.Validate[input]()
	_, _ = form, err
}

func (s *Service) Create(c Context) {
	in := new(input)
	c.ShouldBindJSON(in)
}

type input struct {
	Base
	Name string ` + "`json:\"name\"`" + `
	Tags []string ` + "`json:\"tags\"`" + `
}

type Base struct {
	ID int ` + "`json:\"id\"`" + `
}
`,
		"internal/users/users_test.go": "package users\nfunc init() { r.Get(\"/from-a-test\", h) }\n",
		"vendor/x/x.go":                "package x\nfunc init() { r.Get(\"/vendored\", h) }\n",
		"broken.go":                    "package main\nfunc {",
	})
	res, err := Discover(root)
	if err != nil {
		t.Fatal(err)
	}
	want := `GET /users -> list
POST /users -> h.Create
GET /health -> health
POST /api/orders -> orders
ANY /static/ -> http.FileServer(http.Dir("static"))
ANY /host/{id} -> func literal
GET /ping -> health
GET /api/items/:id -> auth(health)
DELETE /api/v1/items/:id -> health
POST /admin/reset -> health
PUT /admin/flags/{name} -> health
GET /g/things -> health
POST /g/things -> health
PATCH /m -> health
OPTIONS /o -> health`
	// The users package is reached through v1, so it sits under it.
	want = strings.Replace(want, "GET /users -> list\nPOST /users -> h.Create", "GET /api/v1/users -> list\nPOST /api/v1/users -> h.Create\nPUT /api/v1/users/:id -> update", 1)
	if got := lines(res); got != want {
		t.Errorf("routes:\n%s\n\nwant:\n%s", got, want)
	}
	if strings.Join(res.Listen, " ") != ":8080 localhost:9090" {
		t.Errorf("listen %v", res.Listen)
	}
	if len(res.Unparsed) != 1 || res.Unparsed[0] != "broken.go" {
		t.Errorf("unparsed %v", res.Unparsed)
	}

	by := map[string]Route{}
	for _, r := range res.Routes {
		by[r.Method+" "+r.Path] = r
	}
	orders := by["POST /api/orders"]
	if orders.HandlerFile != "main.go" || orders.HandlerLine == 0 || orders.HandlerLine == orders.Line {
		t.Errorf("orders handler at %s:%d (registered at %d)", orders.HandlerFile, orders.HandlerLine, orders.Line)
	}
	if strings.Join(orders.Query, ",") != "page" {
		t.Errorf("orders query %v", orders.Query)
	}
	wantBody := `{
  "customer": "",
  "items": [
    {
      "sku": "",
      "qty": 0
    }
  ],
  "paid": false,
  "Total": 0
}`
	if orders.Body != wantBody {
		t.Errorf("orders body:\n%s", orders.Body)
	}
	list := by["GET /api/v1/users"]
	if list.HandlerFile != "internal/users/users.go" || strings.Join(list.Query, ",") != "limit,q" {
		t.Errorf("list %+v", list)
	}
	create := by["POST /api/v1/users"]
	if create.HandlerFile != "internal/users/users.go" || !strings.Contains(create.Body, `"id": 0`) ||
		!strings.Contains(create.Body, `"tags": []`) {
		t.Errorf("create %+v", create)
	}
	if generic := by["PUT /api/v1/users/:id"]; !strings.Contains(generic.Body, `"name": ""`) {
		t.Errorf("a body named by a type argument: %+v", generic)
	}
	if wrapped := by["GET /api/items/:id"]; wrapped.HandlerFile != "main.go" {
		t.Errorf("a wrapped handler was not found: %+v", wrapped)
	}

	// From routes to requests.
	req := by["DELETE /api/v1/items/:id"].Request()
	if req.Method != "DELETE" || req.URL != "{{base}}/api/v1/items/{{id}}" {
		t.Errorf("request %+v", req)
	}
	if req := orders.Request(); req.Body == nil || req.Body.Type != apiclient.BodyJSON || len(req.Params) != 1 || !req.Params[0].Disabled {
		t.Errorf("orders request %+v", req)
	}
	if name := by["PUT /admin/flags/{name}"].Name(); name != "PUT admin flags name" {
		t.Errorf("name %q", name)
	}
	if name := (Route{Method: Any, Path: "/"}).Name(); name != "GET root" {
		t.Errorf("root name %q", name)
	}

	// From a request back to its route.
	for _, c := range []struct{ method, address, want string }{
		{"GET", "{{base}}/api/items/42", "GET /api/items/:id"},
		{"DELETE", "http://localhost:8080/api/v1/items/{{id}}?force=1", "DELETE /api/v1/items/:id"},
		{"get", "{{base}}/health", "GET /health"},
		{"POST", "{{base}}/g/things/", "POST /g/things"},
		{"GET", "https://example.com/static", "ANY /static/"},
	} {
		r, ok := Find(res.Routes, c.method, c.address)
		if !ok || r.Method+" "+r.Path != c.want {
			t.Errorf("%s %s found %s %s (%v), want %s", c.method, c.address, r.Method, r.Path, ok, c.want)
		}
	}
	if _, ok := Find(res.Routes, "PUT", "{{base}}/health"); ok {
		t.Error("a route was found for the wrong method")
	}
	if _, ok := Find(res.Routes, "GET", "{{base}}/nothing/here"); ok {
		t.Error("a route was found for an unknown path")
	}
	// A fixed segment beats a parameter.
	pair := []Route{{Method: "GET", Path: "/users/{id}", Handler: "show"}, {Method: "GET", Path: "/users/export", Handler: "export"}}
	if r, _ := Find(pair, "GET", "{{base}}/users/export"); r.Handler != "export" {
		t.Errorf("found %s for /users/export", r.Handler)
	}

	// Into a collection, twice: the second time adds nothing, even
	// after a request was renamed.
	store := apiclient.Open(root)
	done, err := Import(store, "shop", res.Routes, res.Listen)
	if err != nil || len(done.Created) != len(res.Routes) || done.Existing != 0 {
		t.Fatalf("import: %+v %v", done, err)
	}
	c, _ := store.Collection("shop")
	if c.Variables["base"] != "http://localhost:8080" {
		t.Errorf("base %q", c.Variables["base"])
	}
	if ids, _ := store.RequestIDs("shop/api"); len(ids) != 6 {
		t.Errorf("the api folder has %v", ids)
	}
	if f := (Route{Path: "/{tenant}/users"}).Folder(); f != "" {
		t.Errorf("a route starting with a parameter went in folder %q", f)
	}
	if err := store.Move("shop/health/GET health", "shop/is it up"); err != nil {
		t.Fatal(err)
	}
	again, err := Import(store, "shop", res.Routes, res.Listen)
	if err != nil || len(again.Created) != 0 || again.Existing != len(res.Routes) {
		t.Errorf("second import: %+v %v", again, err)
	}
	if r, _ := Find(pair, "GET", "{{base}}/users/{{id}}"); r.Handler != "show" {
		t.Errorf("found %s for /users/{{id}}", r.Handler)
	}
	// A parameter does not pass for the fixed path next to it.
	pairStore := apiclient.Open(t.TempDir())
	if done, err := Import(pairStore, "pair", pair, nil); err != nil || len(done.Created) != 2 {
		t.Errorf("import of /users/{id} and /users/export: %+v %v", done, err)
	}
	if done, err := Import(pairStore, "pair", pair, nil); err != nil || len(done.Created) != 0 {
		t.Errorf("second import of the pair: %+v %v", done, err)
	}
	if _, err := Import(store, "a/b", res.Routes, nil); err == nil {
		t.Error("a folder was accepted as a collection")
	}
}
