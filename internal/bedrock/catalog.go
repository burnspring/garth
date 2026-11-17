package bedrock

import (
	"context"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/config"
	bedrockctl "github.com/aws/aws-sdk-go-v2/service/bedrock"
	"github.com/aws/aws-sdk-go-v2/service/bedrock/types"
)

// Price is a model's list price in USD per million tokens. Cache writes are
// the 5-minute TTL's (1.25x input).
type Price struct {
	Input, Output, CacheRead, CacheWrite float64
	Context                              string
}

// prices are Anthropic's list prices by model family (as published
// 2026-11). Bedrock bills on its own price list, which can differ by region
// and over time: these seed a model's prices, and an administrator corrects
// them on Admin → Models.
var prices = []struct {
	family string
	label  string
	p      Price
}{
	{"claude-fable-5-2", "Claude Fable 5.2", Price{8, 40, 0.20, 10, "1M"}},
	{"claude-fable-5-1", "Claude Fable 5.1", Price{10, 50, 0.25, 12.5, "1M"}},
	{"claude-fable-5", "Claude Fable 5", Price{10, 50, 1, 12.5, "1M"}},
	{"claude-opus-5-5", "Claude Opus 5.5", Price{4, 20, 0.20, 5, "1M"}},
	{"claude-opus-5", "Claude Opus 5", Price{5, 25, 0.5, 6.25, "1M"}},
	{"claude-opus-4-8", "Claude Opus 4.8", Price{5, 25, 0.5, 6.25, "1M"}},
	{"claude-opus-4-7", "Claude Opus 4.7", Price{5, 25, 0.5, 6.25, "1M"}},
	{"claude-opus-4-6", "Claude Opus 4.6", Price{5, 25, 0.5, 6.25, "1M"}},
	{"claude-opus-4-5", "Claude Opus 4.5", Price{5, 25, 0.5, 6.25, "200K"}},
	{"claude-opus-4-1", "Claude Opus 4.1", Price{15, 75, 1.5, 18.75, "200K"}},
	{"claude-sonnet-5-5", "Claude Sonnet 5.5", Price{2, 10, 0.10, 2.5, "1M"}},
	{"claude-sonnet-5", "Claude Sonnet 5", Price{2, 10, 0.2, 2.5, "1M"}},
	{"claude-sonnet-4-6", "Claude Sonnet 4.6", Price{3, 15, 0.3, 3.75, "1M"}},
	{"claude-sonnet-4-5", "Claude Sonnet 4.5", Price{3, 15, 0.3, 3.75, "200K"}},
	{"claude-haiku-5-5", "Claude Haiku 5.5", Price{0.10, 0.50, 0.01, 0.125, "1M"}},
	{"claude-haiku-4-5", "Claude Haiku 4.5", Price{1, 5, 0.1, 1.25, "200K"}},
	{"claude-3-haiku", "Claude 3 Haiku", Price{0.25, 1.25, 0.03, 0.3, "200K"}},
	{"claude-3-sonnet", "Claude 3 Sonnet", Price{3, 15, 0.3, 3.75, "200K"}},
}

// family pulls "claude-opus-5-5" out of "us.anthropic.claude-opus-5-5" or
// "anthropic.claude-haiku-4-5-20251001-v1:0".
var (
	familyRe   = regexp.MustCompile(`claude-[a-z]+-\d+(?:-\d+)?|claude-\d+-[a-z]+`)
	dateSuffix = regexp.MustCompile(`-\d{6,}$`)
)

// Lookup returns the label and list price for a Bedrock model or inference
// profile id, if its family is known.
func Lookup(id string) (string, Price, bool) {
	f := familyRe.FindString(id)
	if f == "" {
		return "", Price{}, false
	}
	// A date suffix ("-20251001") is not a minor version.
	f = dateSuffix.ReplaceAllString(f, "")
	for _, p := range prices {
		if p.family == f {
			return p.label, p.p, true
		}
	}
	return "", Price{}, false
}

// Offer is a model this account could add.
type Offer struct {
	ID     string // the inference profile id sessions call
	Label  string
	Access string // granted | pending | not_requested
	Price  Price
	Known  bool // a list price was found
}

// Catalog reads what Bedrock offers in the region: Anthropic's inference
// profiles, and whether the account has been granted each model.
type Catalog struct {
	client *bedrockctl.Client
	region string

	mu     sync.Mutex
	cached []Offer
	at     time.Time
}

func NewCatalog(ctx context.Context, region string) (*Catalog, error) {
	cfg, err := config.LoadDefaultConfig(ctx, config.WithRegion(region))
	if err != nil {
		return nil, err
	}
	return &Catalog{client: bedrockctl.NewFromConfig(cfg), region: region}, nil
}

// Offers lists the region's Anthropic models, refreshed every ten minutes.
// Cross-region profiles of the region's geography (us.…) and global ones are
// listed; single-region model ids are not, since the newer models are
// served only through a profile.
func (c *Catalog) Offers(ctx context.Context) ([]Offer, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.cached != nil && time.Since(c.at) < 10*time.Minute {
		return c.cached, nil
	}
	geo := strings.SplitN(c.region, "-", 2)[0] + "."
	var out []Offer
	p := bedrockctl.NewListInferenceProfilesPaginator(c.client, &bedrockctl.ListInferenceProfilesInput{})
	access := map[string]string{}
	for p.HasMorePages() {
		page, err := p.NextPage(ctx)
		if err != nil {
			return nil, fmt.Errorf("list inference profiles: %w", err)
		}
		for _, ip := range page.InferenceProfileSummaries {
			id := aws.ToString(ip.InferenceProfileId)
			if !strings.Contains(id, "anthropic.") || !(strings.HasPrefix(id, geo) || strings.HasPrefix(id, "global.")) {
				continue
			}
			label, price, known := Lookup(id)
			if label == "" {
				label = strings.TrimPrefix(aws.ToString(ip.InferenceProfileName), "US ")
			}
			if strings.HasPrefix(id, "global.") {
				label += " (global)"
			}
			fm := ""
			if len(ip.Models) > 0 {
				arn := aws.ToString(ip.Models[0].ModelArn)
				fm = arn[strings.LastIndex(arn, "/")+1:]
			}
			if _, ok := access[fm]; !ok && fm != "" {
				access[fm] = c.access(ctx, fm)
			}
			out = append(out, Offer{ID: id, Label: label, Access: access[fm], Price: price, Known: known})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID > out[j].ID })
	c.cached, c.at = out, time.Now()
	return out, nil
}

// access is the account's standing on one foundation model.
func (c *Catalog) access(ctx context.Context, modelID string) string {
	a, err := c.client.GetFoundationModelAvailability(ctx, &bedrockctl.GetFoundationModelAvailabilityInput{ModelId: aws.String(modelID)})
	if err != nil {
		return "not_requested"
	}
	if a.AuthorizationStatus == types.AuthorizationStatusAuthorized && a.EntitlementAvailability == types.EntitlementAvailabilityAvailable {
		if a.AgreementAvailability == nil || a.AgreementAvailability.Status == types.AgreementStatusAvailable {
			return "granted"
		}
		return "pending"
	}
	if a.AgreementAvailability != nil && a.AgreementAvailability.Status == types.AgreementStatusPending {
		return "pending"
	}
	return "not_requested"
}
