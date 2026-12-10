package ui

import (
	"context"
	"fmt"
	"os"
	"time"

	gtksource "github.com/diamondburned/gotk4-sourceview/pkg/gtksource/v5"
	coreglib "github.com/diamondburned/gotk4/pkg/core/glib"
	"github.com/diamondburned/gotk4/pkg/gio/v2"
	"github.com/diamondburned/gotk4/pkg/gtk/v4"

	"goforge/internal/lsp"
)

var selfTesting = os.Getenv("GOFORGE_SELFTEST") != ""

// proposal is a GObject implementing GtkSourceCompletionProposal that carries
// one gopls completion item.
type proposal struct {
	coreglib.Object
	item lsp.CompletionItem
}

var proposalType = coreglib.RegisterSubclass[*proposal](
	coreglib.WithOverrides(func(p *proposal) gtksource.CompletionProposalOverrides {
		return gtksource.CompletionProposalOverrides{
			TypedText: func() string { return p.item.Label },
		}
	}),
)

// provider is a GObject implementing GtkSourceCompletionProvider on top of
// the gopls client.
type provider struct {
	coreglib.Object
	client *lsp.Client
	path   string
	// items maps the native pointer of each live proposal to its gopls item.
	// The binding hands proposals back as the interface wrapper type, not as
	// our Go subclass, so the Go-side data is looked up by identity.
	items     map[uintptr]lsp.CompletionItem
	displayed bool
}

var providerType = coreglib.RegisterSubclass[*provider](
	coreglib.WithOverrides(func(p *provider) gtksource.CompletionProviderOverrides {
		return gtksource.CompletionProviderOverrides{
			Title:    func() string { return "gopls" },
			Priority: func(*gtksource.CompletionContext) int { return 100 },
			IsTrigger: func(_ *gtk.TextIter, ch uint32) bool {
				return ch == '.'
			},
			// PopulateFinish is left nil on purpose: GtkSourceView's default
			// async implementation wraps the synchronous Populate.
			Populate: p.populate,
			Refilter: func(ctx *gtksource.CompletionContext, _ gio.ListModeller) {
				if model, err := p.populate(ctx); err == nil {
					ctx.SetProposalsForProvider(p.iface(), model)
				}
			},
			Display:  p.display,
			Activate: p.activate,
		}
	}),
)

// iface views the Go subclass as the GtkSourceCompletionProvider interface
// type the binding's functions expect.
func (p *provider) iface() *gtksource.CompletionProvider {
	return &gtksource.CompletionProvider{Object: &p.Object}
}

func newProvider(client *lsp.Client, path string) *provider {
	p := providerType.New()
	p.client = client
	p.path = path
	return p
}

// populate asks gopls for proposals at the cursor.
//
// Known limitation: the binding only exposes the synchronous vfunc, so this
// blocks the GTK main loop for the duration of the request. It is bounded by
// a short timeout; the real editor must populate asynchronously.
func (p *provider) populate(sctx *gtksource.CompletionContext) (*gio.ListModel, error) {
	store := gio.NewListStore(proposalType.Type())

	_, end, ok := sctx.Bounds()
	if !ok {
		return &store.ListModel, nil
	}
	// Known limitation: LSP wants UTF-16 offsets; LineOffset counts characters,
	// which differs only for runes outside the BMP.
	pos := lsp.Position{Line: end.Line(), Character: end.LineOffset()}

	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()
	items, err := p.client.Completion(ctx, p.path, pos)
	if err != nil {
		return nil, err
	}
	p.items = make(map[uintptr]lsp.CompletionItem, len(items))
	for _, it := range items {
		prop := proposalType.New()
		prop.item = it
		p.items[prop.Native()] = it
		store.Append(&prop.Object)
	}
	if selfTesting {
		fmt.Printf("populate: %d items at %d:%d\n", len(items), pos.Line, pos.Character)
	}
	return &store.ListModel, nil
}

func (p *provider) display(_ *gtksource.CompletionContext, cp gtksource.CompletionProposaller, cell *gtksource.CompletionCell) {
	item, ok := p.items[coreglib.BaseObject(cp).Native()]
	if !ok {
		return
	}
	if selfTesting && !p.displayed {
		p.displayed = true
		fmt.Printf("display: first row %q\n", item.Label)
	}
	switch cell.Column() {
	case gtksource.SourceCompletionColumnTypedText:
		cell.SetText(item.Label)
	case gtksource.SourceCompletionColumnComment:
		cell.SetText(item.Detail)
	}
}

func (p *provider) activate(sctx *gtksource.CompletionContext, cp gtksource.CompletionProposaller) {
	item, ok := p.items[coreglib.BaseObject(cp).Native()]
	if !ok {
		return
	}
	begin, end, ok := sctx.Bounds()
	if !ok {
		return
	}
	buf := sctx.Buffer()
	buf.BeginUserAction()
	buf.Delete(begin, end)
	buf.Insert(begin, item.Text())
	buf.EndUserAction()
}
