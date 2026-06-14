package bls

import (
	"context"
	"fmt"
	"strings"

	"github.com/tamnd/any-cli/kit"
	"github.com/tamnd/any-cli/kit/errs"
)

// domain.go exposes bls as a kit Domain: a driver that a multi-domain
// host (ant) enables with a single blank import,
//
//	import _ "github.com/tamnd/bls-cli/bls"
//
// The init below registers it; the host then dereferences bls:// URIs by
// routing to the operations Register installs. The same Domain also builds
// the standalone bls binary (see cli.NewApp), so the binary and a host share
// one source of truth.
func init() { kit.Register(Domain{}) }

// Domain is the BLS driver. It carries no state; the per-run client is built
// by the factory Register hands kit.
type Domain struct{}

// Host is the canonical BLS API host.
const Host = "api.bls.gov"

// Info describes the scheme, the hostnames a pasted link is matched against,
// and the identity reused for the binary's help and version.
func (Domain) Info() kit.DomainInfo {
	return kit.DomainInfo{
		Scheme: "bls",
		Hosts:  []string{Host},
		Identity: kit.Identity{
			Binary: "bls",
			Short:  "A command line for the Bureau of Labor Statistics public data API.",
			Long: `A command line for the Bureau of Labor Statistics (BLS) Public Data API.

bls reads public BLS time series data over HTTPS, shapes it into clean records,
and prints output that pipes into the rest of your tools. No API key required
for the public tier.`,
			Site: "https://www.bls.gov/developers/",
			Repo: "https://github.com/tamnd/bls-cli",
		},
	}
}

// Register installs the client factory and every operation onto app.
func (Domain) Register(app *kit.App) {
	app.SetClient(newClient)

	// Single series op: fetches one BLS series by ID.
	kit.Handle(app, kit.OpMeta{
		Name:     "series",
		Group:    "read",
		Single:   true,
		Summary:  "Get data for a single BLS series",
		URIType:  "series",
		Resolver: true,
		Args:     []kit.Arg{{Name: "series_id", Help: "BLS series ID (e.g. LNS14000000)"}},
	}, getSeries)

	// Multi series op: fetches multiple BLS series at once via POST.
	kit.Handle(app, kit.OpMeta{
		Name:    "multi",
		Group:   "read",
		List:    true,
		Summary: "Get data for multiple BLS series at once",
		URIType: "series",
		Args:    []kit.Arg{{Name: "series_ids", Help: "BLS series IDs", Variadic: true}},
	}, getMulti)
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

type seriesIn struct {
	SeriesID  string  `kit:"arg" help:"BLS series ID (e.g. LNS14000000)"`
	StartYear string  `kit:"flag" help:"start year (e.g. 2022)"`
	EndYear   string  `kit:"flag" help:"end year (e.g. 2023)"`
	Latest    bool    `kit:"flag" help:"return only the latest data point"`
	Limit     int     `kit:"flag,inherit" help:"max data points to return"`
	Client    *Client `kit:"inject"`
}

type multiIn struct {
	SeriesIDs []string `kit:"arg,variadic" help:"BLS series IDs"`
	StartYear string   `kit:"flag" help:"start year (e.g. 2022)"`
	EndYear   string   `kit:"flag" help:"end year (e.g. 2023)"`
	Limit     int      `kit:"flag,inherit" help:"max data points per series"`
	Client    *Client  `kit:"inject"`
}

// --- handlers ---

func getSeries(ctx context.Context, in seriesIn, emit func(*SeriesData) error) error {
	sd, err := in.Client.Series(ctx, in.SeriesID, SeriesOptions{
		StartYear: in.StartYear,
		EndYear:   in.EndYear,
		Latest:    in.Latest,
		Limit:     in.Limit,
	})
	if err != nil {
		return mapErr(err)
	}
	return emit(sd)
}

func getMulti(ctx context.Context, in multiIn, emit func(*SeriesData) error) error {
	if len(in.SeriesIDs) == 0 {
		return errs.Usage("at least one series ID is required")
	}
	results, err := in.Client.MultiSeries(ctx, in.SeriesIDs, SeriesOptions{
		StartYear: in.StartYear,
		EndYear:   in.EndYear,
		Limit:     in.Limit,
	})
	if err != nil {
		return mapErr(err)
	}
	for _, sd := range results {
		if err := emit(sd); err != nil {
			return err
		}
	}
	return nil
}

// --- Resolver: the URI-native string functions, pure and network-free ---

// Classify turns a BLS series ID or URL into (type, id).
func (Domain) Classify(input string) (uriType, id string, err error) {
	input = strings.TrimSpace(input)
	// Accept a bare series ID like LNS14000000
	if input == "" {
		return "", "", errs.Usage("empty BLS reference")
	}
	// If it looks like a URL, extract the series ID from the path.
	if strings.HasPrefix(input, "http://") || strings.HasPrefix(input, "https://") {
		// e.g. https://api.bls.gov/publicAPI/v2/timeseries/data/LNS14000000
		parts := strings.Split(strings.TrimRight(input, "/"), "/")
		id = parts[len(parts)-1]
	} else {
		id = input
	}
	if id == "" {
		return "", "", errs.Usage("unrecognized BLS reference: %q", input)
	}
	return "series", id, nil
}

// Locate is the inverse: the live https URL for a (type, id).
func (Domain) Locate(uriType, id string) (string, error) {
	if uriType != "series" {
		return "", errs.Usage("bls has no resource type %q", uriType)
	}
	return fmt.Sprintf("https://%s/publicAPI/v2/timeseries/data/%s", Host, id), nil
}

// --- helpers ---

func mapErr(err error) error {
	return err
}
