package frankfurter

import (
	"context"
	"net/url"
	"strings"

	"github.com/tamnd/any-cli/kit"
	"github.com/tamnd/any-cli/kit/errs"
)

// domain.go exposes frankfurter as a kit Domain: a driver that a multi-domain
// host (ant) enables with a single blank import,
//
//	import _ "github.com/tamnd/frankfurter-cli/frankfurter"
//
// The same Domain also builds the standalone frankfurter binary (see cli.NewApp),
// so the binary and a host share one source of truth.
func init() { kit.Register(Domain{}) }

// Domain is the frankfurter driver.
type Domain struct{}

// Info describes the scheme, the hostnames a pasted link is matched against, and
// the identity reused for the binary's help and version.
func (Domain) Info() kit.DomainInfo {
	return kit.DomainInfo{
		Scheme: "frankfurter",
		Hosts:  []string{Host},
		Identity: kit.Identity{
			Binary: "frankfurter",
			Short:  "CLI for Frankfurter ECB exchange rate API",
			Long: `CLI for Frankfurter ECB exchange rate API

frankfurter reads ECB exchange rate data over plain HTTPS, shapes it into
clean records, and prints output that pipes into the rest of your tools. No API
key, nothing to run alongside it.`,
			Site: Host,
			Repo: "https://github.com/tamnd/frankfurter-cli",
		},
	}
}

// Register installs the client factory and every operation onto app.
func (Domain) Register(app *kit.App) {
	app.SetClient(newClient)

	kit.Handle(app, kit.OpMeta{Name: "latest", Group: "read", Single: true,
		Summary: "Fetch the latest ECB exchange rates", URIType: "rate", Resolver: true,
		Args: []kit.Arg{{Name: "from", Help: "base currency code (default EUR)"}}}, getLatest)

	kit.Handle(app, kit.OpMeta{Name: "currencies", Group: "read", List: true,
		Summary: "List all supported currencies", URIType: "currency"}, listCurrencies)
}

// newClient builds the client from the host-resolved config.
func newClient(_ context.Context, cfg kit.Config) (any, error) {
	c := DefaultConfig()
	if cfg.UserAgent != "" {
		c.UserAgent = cfg.UserAgent
	}
	if cfg.Rate > 0 {
		c.Rate = cfg.Rate
	}
	if cfg.Retries > 0 {
		c.Retries = cfg.Retries
	}
	if cfg.Timeout > 0 {
		c.Timeout = cfg.Timeout
	}
	return NewClient(c), nil
}

// --- inputs ---

type latestRef struct {
	From   string  `kit:"arg" help:"base currency code (default EUR)"`
	Client *Client `kit:"inject"`
}

type currenciesRef struct {
	Client *Client `kit:"inject"`
}

// --- handlers ---

func getLatest(ctx context.Context, in latestRef, emit func(*Rate) error) error {
	r, err := in.Client.Latest(ctx, in.From, nil)
	if err != nil {
		return mapErr(err)
	}
	return emit(&r)
}

func listCurrencies(ctx context.Context, in currenciesRef, emit func(*Currency) error) error {
	currencies, err := in.Client.Currencies(ctx)
	if err != nil {
		return mapErr(err)
	}
	for i := range currencies {
		if err := emit(&currencies[i]); err != nil {
			return err
		}
	}
	return nil
}

// --- Resolver ---

// Classify turns any accepted input into the canonical (type, id).
func (Domain) Classify(input string) (uriType, id string, err error) {
	id = canonPath(input)
	if id == "" {
		return "", "", errs.Usage("unrecognized frankfurter reference: %q", input)
	}
	return "rate", id, nil
}

// Locate is the inverse: the live https URL for a (type, id).
func (Domain) Locate(uriType, id string) (string, error) {
	if uriType != "rate" && uriType != "currency" {
		return "", errs.Usage("frankfurter has no resource type %q", uriType)
	}
	return "https://" + Host + "/" + strings.Trim(id, "/"), nil
}

// --- helpers ---

func canonPath(input string) string {
	input = strings.TrimSpace(input)
	if u, err := url.Parse(input); err == nil && (u.Scheme == "http" || u.Scheme == "https") {
		return strings.Trim(u.Path, "/")
	}
	return strings.Trim(input, "/")
}

func mapErr(err error) error {
	return err
}
