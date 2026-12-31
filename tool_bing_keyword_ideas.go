package main

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/spf13/cobra"
)

// Keyword research, from the Ad Insight service: Microsoft's counterpart to
// Google's Keyword Planner.

const (
	// bingMaxSeedKeywords is Microsoft's limit on Queries per request.
	bingMaxSeedKeywords = 200
	// bingDefaultKeywordIdeas is how many ideas are returned by default. The
	// service can answer with 3,000, which is more than an agent can use.
	bingDefaultKeywordIdeas = 50
	// bingSeedSource marks an idea that is one of the caller's own seeds.
	bingSeedSource = "Seed"
)

// bingKeywordIdeaAttributes are the parts of an idea to return. Microsoft
// rejects a request that leaves out Competition.
var bingKeywordIdeaAttributes = []string{"Keyword", "Source", "MonthlySearchCounts", "SuggestedBid", "Competition", "Relevance"}

// BingKeywordIdea is one idea as the REST API returns it.
type BingKeywordIdea struct {
	Keyword string `json:"Keyword"`
	Source  string `json:"Source"`
	// MonthlySearchCounts starts with the most recent month. Like every long in
	// this API the counts are strings.
	MonthlySearchCounts []string `json:"MonthlySearchCounts"`
	SuggestedBid        *float64 `json:"SuggestedBid"`
	Competition         string   `json:"Competition"`
	Relevance           *float64 `json:"Relevance"`
}

// GetKeywordIdeas asks Ad Insight for ideas. Language, location, and network
// are all mandatory, along with seed keywords or a URL.
func (c *BingClient) GetKeywordIdeas(ctx context.Context, accountID string, seeds []string, url, language string, locationIDs []string) ([]BingKeywordIdea, error) {
	locations := make([]map[string]any, 0, len(locationIDs))
	for _, id := range locationIDs {
		locations = append(locations, map[string]any{"Type": "LocationCriterion", "LocationId": id})
	}
	parameters := []map[string]any{
		{"Type": "LanguageSearchParameter", "Languages": []map[string]any{{"Type": "LanguageCriterion", "Language": language}}},
		{"Type": "LocationSearchParameter", "Locations": locations},
		{"Type": "NetworkSearchParameter", "Network": map[string]any{"Type": "NetworkCriterion", "Network": "OwnedAndOperatedAndSyndicatedSearch"}},
	}
	if len(seeds) > 0 {
		parameters = append(parameters, map[string]any{"Type": "QuerySearchParameter", "Queries": seeds})
	}
	if url != "" {
		parameters = append(parameters, map[string]any{"Type": "UrlSearchParameter", "Url": url})
	}
	body := map[string]any{
		"ExpandIdeas":      true,
		"IdeaAttributes":   bingKeywordIdeaAttributes,
		"SearchParameters": parameters,
	}
	var out struct {
		KeywordIdeas []BingKeywordIdea `json:"KeywordIdeas"`
	}
	if err := c.post(ctx, bingInsightService, "KeywordIdeas/Query", accountID, body, &out); err != nil {
		return nil, err
	}
	return out.KeywordIdeas, nil
}

// BingKeywordIdeasArgs seeds keyword discovery.
type BingKeywordIdeasArgs struct {
	AccountID    string   `json:"account_id,omitempty" jsonschema:"the Microsoft Advertising account ID; omit to use the configured default account"`
	SeedKeywords []string `json:"seed_keywords,omitempty" jsonschema:"up to 200 seed keywords to expand into ideas, e.g. ['running shoes','trainers']; give this, url, or both"`
	URL          string   `json:"url,omitempty" jsonschema:"a web page to find keyword ideas on; give this, seed_keywords, or both"`
	LocationIDs  []string `json:"location_ids" jsonschema:"Microsoft location IDs to report searches for, e.g. ['190'] for the United States. Countries, states, metro areas, counties, and cities in the US, UK, Canada, Australia, France, and Germany; not postal codes"`
	Language     string   `json:"language,omitempty" jsonschema:"English (default), French, or German"`
	Limit        int      `json:"limit,omitempty" jsonschema:"maximum number of ideas to return, most relevant first; defaults to 50"`
}

// BingKeywordIdeaRow is one idea, flattened for output.
type BingKeywordIdeaRow struct {
	Keyword string `json:"keyword"`
	Source  string `json:"source,omitempty"`
	// AvgMonthlySearches is the mean of MonthlySearches.
	AvgMonthlySearches *int64 `json:"avg_monthly_searches,omitempty"`
	// MonthlySearches starts with the most recent month.
	MonthlySearches []int64  `json:"monthly_searches,omitempty"`
	Competition     string   `json:"competition,omitempty"`
	SuggestedBid    *float64 `json:"suggested_bid,omitempty"`
	Relevance       *float64 `json:"relevance,omitempty"`
}

// BingKeywordIdeasResult is the structured output of bing_keyword_ideas.
type BingKeywordIdeasResult struct {
	KeywordIdeas []BingKeywordIdeaRow `json:"keyword_ideas"`
	// TotalCount is how many ideas Microsoft returned, before the limit.
	TotalCount int    `json:"total_count"`
	Message    string `json:"message,omitempty"`
}

// bingKeywordIdeaColumns is the table and CSV layout.
var bingKeywordIdeaColumns = []string{"keyword", "source", "avg_monthly_searches", "competition", "suggested_bid", "relevance"}

func (r BingKeywordIdeasResult) tableRows() ([]json.RawMessage, []string) {
	rows := make([]json.RawMessage, 0, len(r.KeywordIdeas))
	for _, idea := range r.KeywordIdeas {
		// The row holds only strings and numbers, so this cannot fail.
		encoded, _ := json.Marshal(idea)
		rows = append(rows, encoded)
	}
	return rows, bingKeywordIdeaColumns
}

// runBingKeywordIdeas discovers keywords from seeds, a page, or both.
func runBingKeywordIdeas(ctx context.Context, c *BingClient, args BingKeywordIdeasArgs) (BingKeywordIdeasResult, error) {
	const tool = "keyword_ideas"
	accountID, err := c.resolveAccountID(args.AccountID)
	if err != nil {
		return BingKeywordIdeasResult{}, err
	}
	var seeds []string
	for _, seed := range args.SeedKeywords {
		if seed = strings.TrimSpace(seed); seed != "" {
			seeds = append(seeds, seed)
		}
	}
	url := strings.TrimSpace(args.URL)
	switch {
	case len(seeds) == 0 && url == "":
		return BingKeywordIdeasResult{}, toolError(tool, fmt.Errorf("give at least one seed keyword, or a url to take ideas from"))
	case len(seeds) > bingMaxSeedKeywords:
		return BingKeywordIdeasResult{}, toolError(tool, fmt.Errorf("%d seed keywords given — Microsoft accepts at most %d per request", len(seeds), bingMaxSeedKeywords))
	case len(args.LocationIDs) == 0:
		return BingKeywordIdeasResult{}, toolError(tool, fmt.Errorf("at least one location ID is required, e.g. 190 for the United States — search volume depends on where you measure it"))
	case args.Limit < 0:
		return BingKeywordIdeasResult{}, toolError(tool, fmt.Errorf("limit must be positive"))
	}
	locationIDs := make([]string, 0, len(args.LocationIDs))
	for _, id := range args.LocationIDs {
		locationID, err := bingEntityID("location_ids", id)
		if err != nil {
			return BingKeywordIdeasResult{}, toolError(tool, err)
		}
		locationIDs = append(locationIDs, locationID)
	}

	ideas, err := c.GetKeywordIdeas(ctx, accountID, seeds, url, bingLanguage(args.Language), locationIDs)
	if err != nil {
		return BingKeywordIdeasResult{}, toolError(tool, err)
	}
	limit := args.Limit
	if limit == 0 {
		limit = bingDefaultKeywordIdeas
	}
	total := len(ideas)
	sortBingKeywordIdeas(ideas)
	ideas = ideas[:min(limit, total)]

	rows := make([]BingKeywordIdeaRow, 0, len(ideas))
	for _, idea := range ideas {
		row := BingKeywordIdeaRow{
			Keyword:      idea.Keyword,
			Source:       idea.Source,
			Competition:  idea.Competition,
			SuggestedBid: idea.SuggestedBid,
			Relevance:    idea.Relevance,
		}
		var sum int64
		for _, count := range idea.MonthlySearchCounts {
			n, err := strconv.ParseInt(count, 10, 64)
			if err != nil {
				return BingKeywordIdeasResult{}, toolError(tool, fmt.Errorf("unexpected search count %q for %q", count, idea.Keyword))
			}
			row.MonthlySearches = append(row.MonthlySearches, n)
			sum += n
		}
		if months := int64(len(row.MonthlySearches)); months > 0 {
			avg := sum / months
			row.AvgMonthlySearches = &avg
		}
		rows = append(rows, row)
	}
	res := BingKeywordIdeasResult{KeywordIdeas: rows, TotalCount: total}
	switch {
	case total == 0:
		res.Message = "Microsoft has no keyword ideas for this input."
	case total > len(rows):
		res.Message = fmt.Sprintf("Showing %d of %d ideas, your own seeds first and then the most relevant. Raise limit to see more.", len(rows), total)
	}
	return res, nil
}

// bingLanguage spells a language the way the service wants it, which is
// case-sensitive, and falls back to English. A language not listed here is
// passed on as given, for the service to judge.
func bingLanguage(language string) string {
	language = strings.TrimSpace(language)
	if language == "" {
		return "English"
	}
	for _, known := range []string{"English", "French", "German"} {
		if strings.EqualFold(language, known) {
			return known
		}
	}
	return language
}

// sortBingKeywordIdeas puts the caller's own seeds first, then the most
// relevant ideas, so that a limit drops the least useful ones.
func sortBingKeywordIdeas(ideas []BingKeywordIdea) {
	rank := func(idea BingKeywordIdea) (seed int, relevance float64) {
		if idea.Source == bingSeedSource {
			seed = 1
		}
		if idea.Relevance != nil {
			relevance = *idea.Relevance
		}
		return seed, relevance
	}
	slices.SortStableFunc(ideas, func(a, b BingKeywordIdea) int {
		seedA, relevanceA := rank(a)
		seedB, relevanceB := rank(b)
		return cmp.Or(cmp.Compare(seedB, seedA), cmp.Compare(relevanceB, relevanceA))
	})
}

// --- CLI front-end ---

var (
	bingKeywordIdeasArgs   BingKeywordIdeasArgs
	bingKeywordIdeasFormat string
)

var bingKeywordIdeasCmd = &cobra.Command{
	Use:   "keyword-ideas",
	Short: "Discover keyword ideas from seed keywords or a web page",
	Args:  cobra.NoArgs,
	RunE: func(cmd *cobra.Command, _ []string) error {
		client, err := newBingClient(cmd.Context())
		if err != nil {
			return err
		}
		res, err := runBingKeywordIdeas(cmd.Context(), client, bingKeywordIdeasArgs)
		if err != nil {
			return err
		}
		return printResult(cmd.OutOrStdout(), bingKeywordIdeasFormat, res)
	},
}

func init() {
	addBingAccountFlag(bingKeywordIdeasCmd, &bingKeywordIdeasArgs.AccountID)
	flags := bingKeywordIdeasCmd.Flags()
	flags.StringSliceVar(&bingKeywordIdeasArgs.SeedKeywords, "seed", nil, "seed keyword (repeatable)")
	flags.StringVar(&bingKeywordIdeasArgs.URL, "url", "", "web page to take ideas from")
	flags.StringSliceVar(&bingKeywordIdeasArgs.LocationIDs, "location-id", nil, "Microsoft location ID, e.g. 190 for the United States (required, repeatable)")
	flags.StringVar(&bingKeywordIdeasArgs.Language, "language", "", "English, French, or German (default English)")
	flags.IntVar(&bingKeywordIdeasArgs.Limit, "limit", 0, "maximum number of ideas (default 50)")
	addFormatFlag(bingKeywordIdeasCmd, &bingKeywordIdeasFormat)
	_ = bingKeywordIdeasCmd.MarkFlagRequired("location-id")
}
