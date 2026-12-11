// Package apiclient is the API client: requests kept with the project,
// environments and variables, and sending them over HTTP. It has no user
// interface; the window, the command line and the MCP server are built
// on it.
//
// What is shared and what is not follows the run configurations: files
// under .pudim/api are meant to be committed and never hold a secret,
// only its name; the values live in .pudim/local, which Git ignores.
package apiclient

import (
	"fmt"
	"net/http"
	"strings"
)

// Pair is one named value: a query parameter, a header, a cookie, a form
// field. Disabled keeps it in the file without sending it.
type Pair struct {
	Name     string `json:"name"`
	Value    string `json:"value"`
	Disabled bool   `json:"disabled,omitempty"`
}

// Auth kinds.
const (
	AuthInherit = "inherit" // use the folder's or the collection's
	AuthNone    = "none"
	AuthBasic   = "basic"
	AuthBearer  = "bearer"
	AuthAPIKey  = "apikey"
)

// Auth is how a request identifies itself. Every text field may use
// variables, which is how a token stays out of the shared file:
// "token": "{{access_token}}".
type Auth struct {
	Type     string `json:"type"`
	Username string `json:"username,omitempty"`
	Password string `json:"password,omitempty"`
	Token    string `json:"token,omitempty"`
	// Key and Value are the API key's name and content; In is "header"
	// (the default) or "query".
	Key   string `json:"key,omitempty"`
	Value string `json:"value,omitempty"`
	In    string `json:"in,omitempty"`
}

// Body kinds.
const (
	BodyNone      = "none"
	BodyJSON      = "json"
	BodyXML       = "xml"
	BodyText      = "text"
	BodyForm      = "form"      // application/x-www-form-urlencoded
	BodyMultipart = "multipart" // multipart/form-data
	BodyFile      = "file"      // the file's bytes as they are
)

// Part is one field of a multipart body: a value, or a file to upload.
type Part struct {
	Name     string `json:"name"`
	Value    string `json:"value,omitempty"`
	File     string `json:"file,omitempty"`
	Disabled bool   `json:"disabled,omitempty"`
}

// Body is what a request sends.
type Body struct {
	Type string `json:"type"`
	// Text is the content for json, xml and text.
	Text string `json:"text,omitempty"`
	Form []Pair `json:"form,omitempty"`
	// Parts are the fields of a multipart body.
	Parts []Part `json:"parts,omitempty"`
	// File is the path for a file body, relative to the project.
	File string `json:"file,omitempty"`
	// ContentType overrides the type the kind implies.
	ContentType string `json:"contentType,omitempty"`
}

// Request is one saved request.
type Request struct {
	// Name is filled in from the file's name when the request is saved.
	Name    string `json:"name,omitempty"`
	Method  string `json:"method"`
	URL     string `json:"url"`
	Doc     string `json:"doc,omitempty"`
	Params  []Pair `json:"params,omitempty"`
	Headers []Pair `json:"headers,omitempty"`
	Cookies []Pair `json:"cookies,omitempty"`
	// Auth nil means inherit.
	Auth *Auth `json:"auth,omitempty"`
	Body *Body `json:"body,omitempty"`
	// TimeoutSeconds 0 means the project's default.
	TimeoutSeconds int `json:"timeoutSeconds,omitempty"`
	// Tests are what the response has to satisfy; Extract copies values
	// of it into variables for the requests that follow.
	Tests   []Check   `json:"tests,omitempty"`
	Extract []Extract `json:"extract,omitempty"`
}

// Methods are the ones the client offers.
var Methods = []string{http.MethodGet, http.MethodPost, http.MethodPut, http.MethodPatch,
	http.MethodDelete, http.MethodHead, http.MethodOptions}

// Validate reports what would stop the request from being sent.
func (r *Request) Validate() error {
	if strings.TrimSpace(r.URL) == "" {
		return fmt.Errorf("apiclient: the request has no URL")
	}
	return r.validateShape()
}

// validateShape reports what would stop the request from being saved. A
// request may be saved before it has a URL: that is how a new one starts.
func (r *Request) validateShape() error {
	method := strings.ToUpper(r.Method)
	if !contains(Methods, method) {
		return fmt.Errorf("apiclient: unknown method %q", r.Method)
	}
	for _, c := range r.Tests {
		if err := c.validate(); err != nil {
			return err
		}
	}
	for _, e := range r.Extract {
		if err := e.validate(); err != nil {
			return err
		}
	}
	return r.Auth.validate()
}

func (a *Auth) validate() error {
	if a == nil {
		return nil
	}
	switch a.Type {
	case AuthInherit, AuthNone, AuthBasic, AuthBearer, AuthAPIKey:
		return nil
	}
	return fmt.Errorf("apiclient: unknown authentication %q", a.Type)
}

// Collection is a named tree of requests with what they share.
type Collection struct {
	Name string `json:"name"`
	Doc  string `json:"doc,omitempty"`
	Auth *Auth  `json:"auth,omitempty"`
	// Variables are visible to every request in the collection. Not for
	// secrets: this file is shared.
	Variables map[string]string `json:"variables,omitempty"`
}

// Folder is what a folder's own file may say.
type Folder struct {
	Doc  string `json:"doc,omitempty"`
	Auth *Auth  `json:"auth,omitempty"`
}

// Environment is a named set of variables: Local, Staging, Production.
type Environment struct {
	Name string `json:"name"`
	// Protected marks an environment where a mistake costs something,
	// such as production. Front ends that act for somebody else ask
	// before sending anything but a read there.
	Protected bool              `json:"protected,omitempty"`
	Variables map[string]string `json:"variables,omitempty"`
	// Secrets lists names only. Values are never written to this file.
	Secrets []string `json:"secrets,omitempty"`
}

// Settings are the project's defaults for sending.
type Settings struct {
	// TimeoutSeconds 0 means 30.
	TimeoutSeconds int `json:"timeoutSeconds,omitempty"`
	// NoRedirects stops the client from following redirects.
	NoRedirects bool `json:"noRedirects,omitempty"`
	// InsecureSkipVerify accepts any certificate. For a development
	// server with a self-signed one; never for anything that matters.
	InsecureSkipVerify bool `json:"insecureSkipVerify,omitempty"`
	// CAFile adds certificate authorities; ClientCert and ClientKey are a
	// client certificate. Paths are relative to the project.
	CAFile     string `json:"caFile,omitempty"`
	ClientCert string `json:"clientCert,omitempty"`
	ClientKey  string `json:"clientKey,omitempty"`
	// Variables are visible to every request in the project.
	Variables map[string]string `json:"variables,omitempty"`
}

// Node is one entry of the tree a front end shows: a collection, a
// folder or a request. ID is what the other calls take.
type Node struct {
	ID       string  `json:"id"`
	Name     string  `json:"name"`
	Kind     string  `json:"kind"` // "collection", "folder", "request"
	Method   string  `json:"method,omitempty"`
	URL      string  `json:"url,omitempty"`
	Children []*Node `json:"children,omitempty"`
}
