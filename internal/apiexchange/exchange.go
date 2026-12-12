// Package apiexchange reads collections written by other API clients
// and writes Pudim's in their formats: cURL, Postman, OpenAPI, Insomnia,
// Bruno, and a single-file format of Pudim's own.
//
// Every format goes through one neutral value, the Bundle, so a reader
// knows nothing about the store and a writer nothing about the formats
// it did not write. Nothing here runs a script or follows a link: a
// file from somebody else is only ever read as data.
//
// No translation is complete. What a format says that Pudim has no
// place for (scripts, OAuth flows, examples of responses) is counted in
// the bundle's notes instead of being dropped in silence.
package apiexchange

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"unicode"

	"github.com/gtcesar/pudim/internal/apiclient"
)

// The formats.
const (
	Curl     = "curl"
	Postman  = "postman"
	OpenAPI  = "openapi"
	Insomnia = "insomnia"
	Bruno    = "bruno"
	Pudim    = "pudim"
)

// Formats lists them in the order a front end offers them.
var Formats = []string{Pudim, Postman, OpenAPI, Insomnia, Bruno, Curl}

// maxFile bounds what is read from one file.
const maxFile = 32 << 20

// Entry is one request and the folders it sits in.
type Entry struct {
	Folder  []string
	Request *apiclient.Request
}

// FolderInfo is what a folder says about itself.
type FolderInfo struct {
	Path []string
	Doc  string
	Auth *apiclient.Auth
}

// Env is an environment. Secrets maps each secret's name to its value,
// which is empty when the source only named it.
type Env struct {
	Name      string
	Protected bool
	Variables map[string]string
	Secrets   map[string]string
}

// Bundle is a collection in no format in particular.
type Bundle struct {
	Name      string
	Doc       string
	Auth      *apiclient.Auth
	Variables map[string]string
	Folders   []FolderInfo
	Requests  []Entry
	// Environments come with some formats and stand alone in others.
	Environments []Env
	// Notes say what was not carried over, for the user to read.
	Notes []string
	// loose is set by a reader of single requests (cURL): they are
	// added to a collection rather than being one.
	loose bool
}

func (b *Bundle) note(format string, args ...any) {
	b.Notes = append(b.Notes, fmt.Sprintf(format, args...))
}

// counted adds a note that is worth one line however often it happens.
func (b *Bundle) counted(n int, one, many string) {
	switch {
	case n == 1:
		b.note("%s", one)
	case n > 1:
		b.note(many, n)
	}
}

// Read reads a collection from a file, or from a folder for the formats
// that are one. An empty format means: find out.
func Read(path, format string) (*Bundle, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if info.IsDir() {
		if format != "" && format != Bruno {
			return nil, fmt.Errorf("apiexchange: %s is a folder, and a %s collection is a file", path, format)
		}
		return readBruno(path)
	}
	if info.Size() > maxFile {
		return nil, fmt.Errorf("apiexchange: %s is larger than %d MB", path, maxFile>>20)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	if format == Bruno || (format == "" && strings.HasSuffix(path, ".bru")) {
		return nil, fmt.Errorf("apiexchange: a Bruno collection is a folder; give the folder that holds bruno.json")
	}
	b, err := Parse(data, format)
	if err != nil {
		return nil, err
	}
	if b.Name == "" && !b.loose {
		b.Name = strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))
	}
	return b, nil
}

// Parse reads a collection from the content of a file.
func Parse(data []byte, format string) (*Bundle, error) {
	data = bytes.TrimPrefix(data, []byte("\xef\xbb\xbf"))
	// OpenAPI and Insomnia files are as often YAML as JSON.
	if text := bytes.TrimSpace(data); len(text) > 0 && text[0] != '{' && !isCurl(string(text)) && format != Curl {
		converted, err := fromYAML(data)
		if err != nil {
			return nil, err
		}
		data = converted
	}
	if format == "" {
		var err error
		if format, err = Detect(data); err != nil {
			return nil, err
		}
	}
	var (
		b   *Bundle
		err error
	)
	switch format {
	case Curl:
		b, err = parseCurl(string(data))
	case Postman:
		b, err = parsePostman(data)
	case OpenAPI:
		b, err = parseOpenAPI(data)
	case Insomnia:
		b, err = parseInsomnia(data)
	case Pudim:
		b, err = parsePudim(data)
	case Bruno:
		return nil, fmt.Errorf("apiexchange: a Bruno collection is a folder, not a file")
	default:
		return nil, fmt.Errorf("apiexchange: unknown format %q (want %s)", format, strings.Join(Formats, ", "))
	}
	if err != nil {
		return nil, err
	}
	b.finish()
	return b, nil
}

// Detect tells the format of a file from its content.
func Detect(data []byte) (string, error) {
	text := bytes.TrimSpace(data)
	if len(text) == 0 {
		return "", errors.New("apiexchange: the file is empty")
	}
	if isCurl(string(text)) {
		return Curl, nil
	}
	if text[0] != '{' {
		converted, err := fromYAML(text)
		if err != nil {
			return "", err
		}
		text = converted
	}
	var top map[string]json.RawMessage
	if err := json.Unmarshal(text, &top); err != nil {
		return "", fmt.Errorf("apiexchange: the file is not valid JSON: %v", err)
	}
	has := func(key string) bool { _, ok := top[key]; return ok }
	switch {
	case has("pudim"):
		return Pudim, nil
	case has("openapi"), has("swagger"):
		return OpenAPI, nil
	case has("__export_format"), has("resources") && has("_type"), isInsomnia5(top):
		return Insomnia, nil
	case has("info") && has("item"), has("values") && has("name"):
		return Postman, nil
	}
	return "", errors.New("apiexchange: the file is JSON but not a collection of a format known here " +
		"(Postman v2, OpenAPI 3 or Swagger 2, Insomnia 4 or 5, or Pudim's own)")
}

// ---- names and variables

var (
	badName   = regexp.MustCompile(`[^\pL\pN ._-]+`)
	spaces    = regexp.MustCompile(`\s+`)
	reference = regexp.MustCompile(`\{\{\s*([^{}]*?)\s*\}\}`)
	goodVar   = regexp.MustCompile(`^\$?[A-Za-z_][A-Za-z0-9_.-]*$`)
	badVar    = regexp.MustCompile(`[^A-Za-z0-9_.-]+`)
	// credential matches the names people give to things that must not
	// be shared.
	credential = regexp.MustCompile(`(?i)password|passwd|(^|[-_.])pass$|passphrase|secret|token|api[-_.]?key|credential|authorization|private[-_.]?key|^key$|bearer|session[-_.]?id|^cookie$`)
)

// FileName turns any text into a name the store accepts for a request,
// a folder or a collection.
func FileName(text string) string {
	name := badName.ReplaceAllString(text, " ")
	name = strings.TrimSpace(spaces.ReplaceAllString(name, " "))
	name = strings.TrimLeftFunc(name, func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsNumber(r) })
	if r := []rune(name); len(r) > 60 {
		name = string(r[:60])
	}
	name = strings.TrimRight(name, " .")
	lower := strings.ToLower(name)
	switch {
	case name == "":
		return "unnamed"
	case lower == "collection" || lower == "folder":
		return name + " 1"
	case strings.HasSuffix(lower, ".json"):
		return name[:len(name)-len(".json")] + " json"
	}
	return name
}

// VarName turns the name a format gives a variable into one Pudim
// accepts; most are accepted as they are.
func VarName(name string) string {
	name = strings.TrimSpace(name)
	if goodVar.MatchString(name) {
		return name
	}
	name = strings.Trim(badVar.ReplaceAllString(name, "_"), "_")
	if name == "" {
		return "value"
	}
	if c := name[0]; c >= '0' && c <= '9' || c == '.' || c == '-' {
		name = "v_" + name
	}
	return name
}

// uniquer hands out names that do not collide within one folder. Names
// are compared without case: the files may land on a file system that
// does not tell them apart.
type uniquer map[string]bool

func (u uniquer) take(dir, name string) string {
	candidate := name
	for n := 2; u[strings.ToLower(dir+"/"+candidate)]; n++ {
		candidate = fmt.Sprintf("%s %d", name, n)
	}
	u[strings.ToLower(dir+"/"+candidate)] = true
	return candidate
}

// eachText calls fn for every text of a request a variable may appear
// in, replacing the text with what fn returns.
func eachText(r *apiclient.Request, fn func(string) string) {
	r.URL = fn(r.URL)
	for _, list := range [][]apiclient.Pair{r.Params, r.Headers, r.Cookies} {
		for i := range list {
			list[i].Name, list[i].Value = fn(list[i].Name), fn(list[i].Value)
		}
	}
	eachAuth(r.Auth, fn)
	if b := r.Body; b != nil {
		b.Text, b.File = fn(b.Text), fn(b.File)
		b.Variables, b.Operation = fn(b.Variables), fn(b.Operation)
		for i := range b.Form {
			b.Form[i].Name, b.Form[i].Value = fn(b.Form[i].Name), fn(b.Form[i].Value)
		}
		for i := range b.Parts {
			b.Parts[i].Name, b.Parts[i].Value, b.Parts[i].File = fn(b.Parts[i].Name), fn(b.Parts[i].Value), fn(b.Parts[i].File)
		}
	}
	for i := range r.Tests {
		r.Tests[i].Value = fn(r.Tests[i].Value)
	}
}

func eachAuth(a *apiclient.Auth, fn func(string) string) {
	if a == nil {
		return
	}
	a.Username, a.Password, a.Token = fn(a.Username), fn(a.Password), fn(a.Token)
	a.Key, a.Value = fn(a.Key), fn(a.Value)
	a.TokenURL, a.AuthURL, a.RedirectURL = fn(a.TokenURL), fn(a.AuthURL), fn(a.RedirectURL)
	a.ClientID, a.ClientSecret, a.Scope, a.Audience = fn(a.ClientID), fn(a.ClientSecret), fn(a.Scope), fn(a.Audience)
}

// oauth2 builds OAuth 2.0 settings from another tool's, whose name for
// the grant is its own. It returns nil for a grant Pudim does not have
// (implicit, device), which the reader counts as left out.
func oauth2(grant string, a apiclient.Auth) *apiclient.Auth {
	switch strings.ToLower(strings.NewReplacer(" ", "", "-", "", "_", "").Replace(grant)) {
	case "clientcredentials", "application":
		a.Grant = apiclient.GrantClient
	case "authorizationcode", "authorizationcodewithpkce", "accesscode":
		a.Grant = apiclient.GrantCode
	case "password", "passwordcredentials":
		a.Grant = apiclient.GrantPassword
	default:
		return nil
	}
	if a.Grant != apiclient.GrantPassword {
		a.Username, a.Password = "", ""
	}
	if a.Grant != apiclient.GrantCode {
		a.AuthURL, a.RedirectURL = "", ""
	}
	if a.ClientIn != "body" {
		a.ClientIn = ""
	}
	a.Type = apiclient.AuthOAuth2
	return &a
}

// graphQLJSON is a GraphQL body as the JSON that goes out, for the
// formats with no GraphQL of their own. It is put together as text so
// that a reference among the variables stays one.
func graphQLJSON(b *apiclient.Body) string {
	quoted := func(s string) string {
		var buf bytes.Buffer
		enc := json.NewEncoder(&buf)
		enc.SetEscapeHTML(false)
		_ = enc.Encode(s)
		return strings.TrimSpace(buf.String())
	}
	out := `{"query": ` + quoted(b.Text)
	if vars := strings.TrimSpace(b.Variables); vars != "" {
		out += `, "variables": ` + vars
	}
	if b.Operation != "" {
		out += `, "operationName": ` + quoted(b.Operation)
	}
	return out + "}"
}

// finish does what every reader needs done once the bundle is whole:
// make the references to variables ones Pudim understands, and say
// where a credential was written in the open.
func (b *Bundle) finish() {
	renamed := map[string]bool{}
	fix := func(text string) string {
		if !strings.Contains(text, "{{") {
			return text
		}
		return reference.ReplaceAllStringFunc(text, func(ref string) string {
			name := reference.FindStringSubmatch(ref)[1]
			if name == "" {
				return ref
			}
			good := VarName(name)
			if good != name {
				renamed[name+" → "+good] = true
			}
			return "{{" + good + "}}"
		})
	}
	vars := func(in map[string]string) map[string]string {
		if len(in) == 0 {
			return nil
		}
		out := make(map[string]string, len(in))
		for name, value := range in {
			out[VarName(name)] = fix(value)
		}
		return out
	}
	b.Variables = vars(b.Variables)
	eachAuth(b.Auth, fix)
	for i := range b.Folders {
		eachAuth(b.Folders[i].Auth, fix)
	}
	for i := range b.Environments {
		b.Environments[i].Variables = vars(b.Environments[i].Variables)
		b.Environments[i].Secrets = vars(b.Environments[i].Secrets)
	}
	open := 0
	if literal(b.Auth) {
		open++
	}
	for _, f := range b.Folders {
		if literal(f.Auth) {
			open++
		}
	}
	for _, e := range b.Requests {
		eachText(e.Request, fix)
		found := literal(e.Request.Auth)
		for _, h := range e.Request.Headers {
			if !h.Disabled && credential.MatchString(h.Name) && h.Value != "" && !strings.Contains(h.Value, "{{") {
				found = true
			}
		}
		if found {
			open++
		}
	}
	if len(renamed) > 0 {
		b.note("variables renamed to names Pudim accepts: %s", strings.Join(sortedSet(renamed), ", "))
	}
	var exposed []string
	for name, value := range b.Variables {
		if value != "" && credential.MatchString(name) && !strings.Contains(value, "{{") {
			exposed = append(exposed, name)
		}
	}
	sort.Strings(exposed)
	if len(exposed) > 0 {
		b.note("the collection's variables %s look like credentials and are in a file meant to be shared: "+
			"make them secrets of an environment", strings.Join(exposed, ", "))
	}
	b.counted(open, "one place carries a credential written in it, which ends up in a file meant to be shared: move it to a secret and refer to it as {{name}}",
		"%d places carry a credential written in them, which ends up in files meant to be shared: move them to secrets and refer to them as {{name}}")
}

// literal reports whether an authentication holds a credential itself
// rather than a reference to one.
func literal(a *apiclient.Auth) bool {
	if a == nil {
		return false
	}
	for _, v := range []string{a.Password, a.Token, a.Value, a.ClientSecret} {
		if v != "" && !strings.Contains(v, "{{") {
			return true
		}
	}
	return false
}

func sortedSet(set map[string]bool) []string {
	out := make([]string, 0, len(set))
	for k := range set {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// splitSecrets moves the variables of an environment that look like
// credentials to its secrets: an environment that comes from another
// tool keeps everything in one list, and what it keeps there would
// otherwise be written to a file meant to be shared.
func (e *Env) splitSecrets() (moved []string) {
	for name, value := range e.Variables {
		if value == "" || !credential.MatchString(name) {
			continue
		}
		if e.Secrets == nil {
			e.Secrets = map[string]string{}
		}
		e.Secrets[name] = value
		delete(e.Variables, name)
		moved = append(moved, name)
	}
	sort.Strings(moved)
	return moved
}

// ---- into the store

// Options say where an import goes.
type Options struct {
	// Collection names the collection; empty means the bundle's own name.
	Collection string
	// Merge adds to a collection that exists instead of refusing. What
	// the collection already says about itself is kept.
	Merge bool
}

// Report says what an import did.
type Report struct {
	Collection   string   `json:"collection,omitempty"`
	Requests     []string `json:"requests"`
	Environments []string `json:"environments"`
	// Secrets counts the values stored on this machine.
	Secrets int      `json:"secrets,omitempty"`
	Notes   []string `json:"notes"`
}

// Import writes a bundle into the store. A collection that exists is
// never overwritten, and neither is an environment.
func Import(store *apiclient.Store, b *Bundle, opt Options) (*Report, error) {
	rep := &Report{Requests: []string{}, Environments: []string{}, Notes: append([]string{}, b.Notes...)}
	if len(b.Requests) > 0 || !onlyEnvironments(b) {
		if err := importCollection(store, b, opt, rep); err != nil {
			return nil, err
		}
	}
	for _, env := range b.Environments {
		name := FileName(env.Name)
		switch _, err := store.Environment(name); {
		case err == nil:
			rep.Notes = append(rep.Notes, fmt.Sprintf("the environment %s exists and was left as it is", name))
			continue
		case !errors.Is(err, apiclient.ErrNotFound):
			// It may well exist and be unreadable just now: writing a
			// new one over it would lose it.
			return nil, err
		}
		if moved := env.splitSecrets(); len(moved) > 0 {
			rep.Notes = append(rep.Notes, fmt.Sprintf("in the environment %s, %s look like credentials and were stored as secrets, on this machine only",
				name, strings.Join(moved, ", ")))
		}
		saved := apiclient.Environment{Name: name, Protected: env.Protected, Variables: env.Variables}
		names := make([]string, 0, len(env.Secrets))
		for secret := range env.Secrets {
			names = append(names, secret)
		}
		sort.Strings(names)
		saved.Secrets = names
		if err := store.SaveEnvironment(saved); err != nil {
			return nil, err
		}
		for _, secret := range names {
			if value := env.Secrets[secret]; value != "" {
				if err := store.SetSecret(name, secret, value); err != nil {
					return nil, err
				}
				rep.Secrets++
			}
		}
		rep.Environments = append(rep.Environments, name)
	}
	return rep, nil
}

func onlyEnvironments(b *Bundle) bool {
	return len(b.Environments) > 0 && len(b.Requests) == 0 && len(b.Folders) == 0
}

func importCollection(store *apiclient.Store, b *Bundle, opt Options, rep *Report) (err error) {
	name := opt.Collection
	if name == "" {
		name = b.Name
	}
	if name == "" {
		name = "Imported"
	}
	name = FileName(name)
	rep.Collection = name

	taken := uniquer{}
	_, existsErr := store.Collection(name)
	exists := existsErr == nil
	switch {
	case exists && !opt.Merge && !b.loose:
		return fmt.Errorf("apiexchange: the collection %q exists; import under another name, or add to it", name)
	case exists:
		ids, err := store.RequestIDs(name)
		if err != nil {
			return err
		}
		for _, id := range ids {
			taken[strings.ToLower(id)] = true
		}
	default:
		if err := store.CreateCollection(apiclient.Collection{Name: name, Doc: b.Doc, Auth: validAuth(b.Auth), Variables: b.Variables}); err != nil {
			return err
		}
		// Half a collection is worse than none.
		defer func() {
			if err != nil {
				store.Delete(name)
			}
		}()
	}
	if exists && len(b.Variables) > 0 {
		c, err := store.Collection(name)
		if err != nil {
			return err
		}
		added := false
		for k, v := range b.Variables {
			if _, have := c.Variables[k]; !have {
				if c.Variables == nil {
					c.Variables = map[string]string{}
				}
				c.Variables[k], added = v, true
			}
		}
		if added {
			if err := store.SaveCollection(c); err != nil {
				return err
			}
		}
	}

	// Folder names are settled once, so that a folder's own file and the
	// requests in it agree on where it is.
	dirs := map[string]string{"": name}
	dirOf := func(path []string) string {
		key, id := "", name
		for _, part := range path {
			key += "\x00" + part
			if known, ok := dirs[key]; ok {
				id = known
				continue
			}
			id = id + "/" + taken.take(id, FileName(part))
			dirs[key] = id
		}
		return id
	}
	for _, f := range b.Folders {
		if len(f.Path) == 0 {
			continue
		}
		id := dirOf(f.Path)
		if f.Doc == "" && f.Auth == nil {
			if err := store.CreateFolder(id); err != nil {
				return err
			}
			continue
		}
		if err := store.SaveFolder(id, apiclient.Folder{Doc: f.Doc, Auth: validAuth(f.Auth)}); err != nil {
			return err
		}
	}
	skipped := 0
	for _, e := range b.Requests {
		r := *e.Request
		r.Method = strings.ToUpper(r.Method)
		if !knownMethod(r.Method) {
			skipped++
			continue
		}
		r.Auth = validAuth(r.Auth)
		dir := dirOf(e.Folder)
		label := r.Name
		if label == "" {
			label = r.Method + " " + r.URL
		}
		file := taken.take(dir, FileName(label))
		r.Name = label
		if err := store.SaveRequest(dir+"/"+file, &r); err != nil {
			return fmt.Errorf("apiexchange: %s: %w", label, err)
		}
		rep.Requests = append(rep.Requests, dir+"/"+file)
	}
	if skipped > 0 {
		rep.Notes = append(rep.Notes, fmt.Sprintf("%d request(s) use a method Pudim does not send and were left out", skipped))
	}
	return nil
}

func knownMethod(method string) bool {
	for _, m := range apiclient.Methods {
		if m == method {
			return true
		}
	}
	return false
}

// validAuth drops an authentication of a kind the store would refuse.
func validAuth(a *apiclient.Auth) *apiclient.Auth {
	if a == nil {
		return nil
	}
	switch a.Type {
	case apiclient.AuthInherit, apiclient.AuthNone, apiclient.AuthBasic, apiclient.AuthBearer, apiclient.AuthAPIKey, apiclient.AuthOAuth2:
		return a
	}
	return nil
}

// ---- out of the store

// File is one file of an export. Name may have folders in it, with
// forward slashes, for the formats that are a folder.
type File struct {
	Name string
	Data []byte
}

// Load reads a collection and every environment out of the store. Secret
// values are never read: an export names the secrets and nothing more.
func Load(store *apiclient.Store, collection string) (*Bundle, error) {
	c, err := store.Collection(collection)
	if err != nil {
		return nil, err
	}
	b := &Bundle{Name: c.Name, Doc: c.Doc, Auth: c.Auth, Variables: c.Variables}
	tree, err := store.Tree()
	if err != nil {
		return nil, err
	}
	var walk func(nodes []*apiclient.Node, path []string) error
	walk = func(nodes []*apiclient.Node, path []string) error {
		for _, n := range nodes {
			switch n.Kind {
			case "folder":
				sub := append(append([]string{}, path...), n.Name)
				f, err := store.Folder(n.ID)
				if err != nil {
					return err
				}
				b.Folders = append(b.Folders, FolderInfo{Path: sub, Doc: f.Doc, Auth: f.Auth})
				if err := walk(n.Children, sub); err != nil {
					return err
				}
			case "request":
				r, err := store.Request(n.ID)
				if err != nil {
					return err
				}
				b.Requests = append(b.Requests, Entry{Folder: path, Request: r})
			}
		}
		return nil
	}
	for _, n := range tree {
		if n.ID == collection {
			if err := walk(n.Children, nil); err != nil {
				return nil, err
			}
		}
	}
	envs, err := store.Environments()
	if err != nil {
		return nil, err
	}
	for _, env := range envs {
		e := Env{Name: env.Name, Protected: env.Protected, Variables: env.Variables, Secrets: map[string]string{}}
		for _, name := range env.Secrets {
			e.Secrets[name] = ""
		}
		b.Environments = append(b.Environments, e)
	}
	return b, nil
}

// Export writes a collection in a format. It returns the files and what
// the format had no place for.
func Export(store *apiclient.Store, collection, format string) ([]File, []string, error) {
	b, err := Load(store, collection)
	if err != nil {
		return nil, nil, err
	}
	return Write(b, format)
}

// Write is Export for a bundle already in hand.
func Write(b *Bundle, format string) ([]File, []string, error) {
	out := *b
	out.Notes = nil
	if format != Pudim {
		// The other formats describe HTTP requests; what would come out
		// for a WebSocket is a GET that means something else.
		var kept []Entry
		for _, e := range out.Requests {
			if u := strings.ToLower(strings.TrimSpace(e.Request.URL)); !strings.HasPrefix(u, "ws://") && !strings.HasPrefix(u, "wss://") {
				kept = append(kept, e)
			}
		}
		out.counted(len(out.Requests)-len(kept), "one WebSocket request was left out: this format has no place for it",
			"%d WebSocket requests were left out: this format has no place for them")
		out.Requests = kept
	}
	var (
		files []File
		err   error
	)
	switch format {
	case Pudim:
		files, err = writePudim(&out)
	case Postman:
		files, err = writePostman(&out)
	case OpenAPI:
		files, err = writeOpenAPI(&out)
	case Insomnia:
		files, err = writeInsomnia(&out)
	case Bruno:
		files, err = writeBruno(&out)
	case Curl:
		files, err = writeCurl(&out)
	default:
		err = fmt.Errorf("apiexchange: unknown format %q (want %s)", format, strings.Join(Formats, ", "))
	}
	return files, out.Notes, err
}

// Save writes the files of an export. One file goes to path itself;
// several go under path as a folder, which must not exist or be empty,
// so that an export never mixes with what was there.
func Save(files []File, path string) error {
	if len(files) == 1 && !strings.Contains(files[0].Name, "/") {
		if info, err := os.Stat(path); err == nil && info.IsDir() {
			path = filepath.Join(path, files[0].Name)
		}
		return os.WriteFile(path, files[0].Data, 0o644)
	}
	if entries, err := os.ReadDir(path); err == nil && len(entries) > 0 {
		return fmt.Errorf("apiexchange: %s is not empty; this format is a folder of its own", path)
	}
	for _, f := range files {
		target := filepath.Join(path, filepath.FromSlash(f.Name))
		if rel, err := filepath.Rel(path, target); err != nil || strings.HasPrefix(rel, "..") {
			return fmt.Errorf("apiexchange: %q would be written outside %s", f.Name, path)
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(target, f.Data, 0o644); err != nil {
			return err
		}
	}
	return nil
}

func jsonFile(name string, v any) (File, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(v); err != nil {
		return File{}, err
	}
	return File{Name: name, Data: buf.Bytes()}, nil
}

// ---- Pudim's own single file

// native is a whole collection in one JSON file: what a colleague is
// sent, or what goes into an issue.
type native struct {
	Pudim     string            `json:"pudim"`
	Version   int               `json:"version"`
	Name      string            `json:"name"`
	Doc       string            `json:"doc,omitempty"`
	Auth      *apiclient.Auth   `json:"auth,omitempty"`
	Variables map[string]string `json:"variables,omitempty"`
	Folders   []nativeFolder    `json:"folders,omitempty"`
	Requests  []nativeRequest   `json:"requests"`
	Envs      []nativeEnv       `json:"environments,omitempty"`
}

type nativeFolder struct {
	Path []string        `json:"path"`
	Doc  string          `json:"doc,omitempty"`
	Auth *apiclient.Auth `json:"auth,omitempty"`
}

type nativeRequest struct {
	Folder  []string           `json:"folder,omitempty"`
	Request *apiclient.Request `json:"request"`
}

type nativeEnv struct {
	Name      string            `json:"name"`
	Protected bool              `json:"protected,omitempty"`
	Variables map[string]string `json:"variables,omitempty"`
	Secrets   []string          `json:"secrets,omitempty"`
}

const nativeKind = "api-collection"

func writePudim(b *Bundle) ([]File, error) {
	out := native{Pudim: nativeKind, Version: 1, Name: b.Name, Doc: b.Doc, Auth: b.Auth, Variables: b.Variables,
		Requests: []nativeRequest{}}
	for _, f := range b.Folders {
		out.Folders = append(out.Folders, nativeFolder{Path: f.Path, Doc: f.Doc, Auth: f.Auth})
	}
	for _, e := range b.Requests {
		out.Requests = append(out.Requests, nativeRequest{Folder: e.Folder, Request: e.Request})
	}
	for _, env := range b.Environments {
		names := make([]string, 0, len(env.Secrets))
		for name := range env.Secrets {
			names = append(names, name)
		}
		sort.Strings(names)
		out.Envs = append(out.Envs, nativeEnv{Name: env.Name, Protected: env.Protected, Variables: env.Variables, Secrets: names})
	}
	f, err := jsonFile(FileName(b.Name)+".pudim.json", out)
	return []File{f}, err
}

func parsePudim(data []byte) (*Bundle, error) {
	var in native
	if err := json.Unmarshal(data, &in); err != nil {
		return nil, fmt.Errorf("apiexchange: %v", err)
	}
	if in.Pudim != nativeKind {
		return nil, fmt.Errorf("apiexchange: this is not a collection exported by Pudim")
	}
	if in.Version > 1 {
		return nil, fmt.Errorf("apiexchange: this collection was written by a newer Pudim (format %d)", in.Version)
	}
	b := &Bundle{Name: in.Name, Doc: in.Doc, Auth: in.Auth, Variables: in.Variables}
	for _, f := range in.Folders {
		b.Folders = append(b.Folders, FolderInfo{Path: f.Path, Doc: f.Doc, Auth: f.Auth})
	}
	for _, r := range in.Requests {
		if r.Request == nil {
			continue
		}
		b.Requests = append(b.Requests, Entry{Folder: r.Folder, Request: r.Request})
	}
	for _, env := range in.Envs {
		e := Env{Name: env.Name, Protected: env.Protected, Variables: env.Variables, Secrets: map[string]string{}}
		for _, name := range env.Secrets {
			e.Secrets[name] = ""
		}
		b.Environments = append(b.Environments, e)
	}
	return b, nil
}
