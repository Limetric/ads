package main

import (
	"context"

	"github.com/spf13/cobra"
)

// bingAdTypes is every ad type the API can return. AdTypes is required, and an
// ad whose type is not named is left out of the answer. "Image" is the one
// value omitted: Microsoft reserves it for future use.
var bingAdTypes = []string{
	"Text", "Product", "AppInstall", "ExpandedText", "DynamicSearch",
	"ResponsiveAd", "ResponsiveSearch", "Hotel",
}

// BingAd is an ad as the REST API returns it: the union of the fields each ad
// type spells its text with.
type BingAd struct {
	ID              string   `json:"Id"`
	Type            string   `json:"Type"`
	Status          string   `json:"Status"`
	EditorialStatus string   `json:"EditorialStatus"`
	FinalURLs       []string `json:"FinalUrls"`
	Path1           string   `json:"Path1"`
	Path2           string   `json:"Path2"`

	// Responsive ads: lists of assets, or a single plain headline.
	Headlines    []bingAssetLink `json:"Headlines"`
	Descriptions []bingAssetLink `json:"Descriptions"`
	Headline     string          `json:"Headline"`
	// Audience ads add long headlines: a list, or the older single one.
	LongHeadlines []bingAssetLink `json:"LongHeadlines"`
	LongHeadline  *bingAssetLink  `json:"LongHeadline"`

	// Expanded text, dynamic search, text, and app install ads.
	Title      string `json:"Title"`
	TitlePart1 string `json:"TitlePart1"`
	TitlePart2 string `json:"TitlePart2"`
	TitlePart3 string `json:"TitlePart3"`
	Text       string `json:"Text"`
	TextPart2  string `json:"TextPart2"`
}

// bingAssetLink ties an asset to an ad. Only text assets are read here.
type bingAssetLink struct {
	Asset struct {
		Text string `json:"Text"`
	} `json:"Asset"`
	PinnedField string `json:"PinnedField"`
}

// ListAds returns every ad in an ad group, of every type.
func (c *BingClient) ListAds(ctx context.Context, accountID, adGroupID string) ([]BingAd, error) {
	body := map[string]any{
		"AdGroupId":              adGroupID,
		"AdTypes":                bingAdTypes,
		"ReturnAdditionalFields": "LongHeadlines",
	}
	var out struct {
		Ads []BingAd `json:"Ads"`
	}
	if err := c.post(ctx, bingCampaignService, "Ads/QueryByAdGroupId", accountID, body, &out); err != nil {
		return nil, err
	}
	return out.Ads, nil
}

// BingAdsArgs lists the ads in one ad group.
type BingAdsArgs struct {
	AccountID string `json:"account_id,omitempty" jsonschema:"the Microsoft Advertising account ID; omit to use the configured default account"`
	AdGroupID string `json:"ad_group_id" jsonschema:"the ad group whose ads to list (from bing_ad_groups)"`
}

// BingAdText is one headline or description.
type BingAdText struct {
	Text string `json:"text"`
	// PinnedTo is the position a responsive search ad's text is fixed to.
	PinnedTo string `json:"pinned_to,omitempty"`
}

// BingAdRow is one ad, flattened for output.
type BingAdRow struct {
	AdID            string       `json:"ad_id"`
	AdType          string       `json:"ad_type,omitempty"`
	Status          string       `json:"status,omitempty"`
	EditorialStatus string       `json:"editorial_status,omitempty"`
	Headlines       []BingAdText `json:"headlines,omitempty"`
	LongHeadlines   []BingAdText `json:"long_headlines,omitempty"`
	Descriptions    []BingAdText `json:"descriptions,omitempty"`
	Path1           string       `json:"path1,omitempty"`
	Path2           string       `json:"path2,omitempty"`
	FinalURLs       []string     `json:"final_urls,omitempty"`
}

// BingAdsResult is the structured output of bing_ads.
type BingAdsResult struct {
	Ads        []BingAdRow `json:"ads"`
	TotalCount int         `json:"total_count"`
}

// runBingAds lists the ads in an ad group.
func runBingAds(ctx context.Context, c *BingClient, args BingAdsArgs) (BingAdsResult, error) {
	accountID, err := c.resolveAccountID(args.AccountID)
	if err != nil {
		return BingAdsResult{}, err
	}
	adGroupID, err := bingEntityID("ad_group_id", args.AdGroupID)
	if err != nil {
		return BingAdsResult{}, err
	}
	ads, err := c.ListAds(ctx, accountID, adGroupID)
	if err != nil {
		return BingAdsResult{}, toolError("ads", err)
	}
	rows := make([]BingAdRow, 0, len(ads))
	for _, ad := range ads {
		longHeadlines := ad.LongHeadlines
		if len(longHeadlines) == 0 && ad.LongHeadline != nil {
			longHeadlines = []bingAssetLink{*ad.LongHeadline}
		}
		rows = append(rows, BingAdRow{
			AdID:            ad.ID,
			AdType:          ad.Type,
			Status:          ad.Status,
			EditorialStatus: ad.EditorialStatus,
			Headlines:       bingAdTexts(ad.Headlines, ad.Headline, ad.Title, ad.TitlePart1, ad.TitlePart2, ad.TitlePart3),
			LongHeadlines:   bingAdTexts(longHeadlines),
			Descriptions:    bingAdTexts(ad.Descriptions, ad.Text, ad.TextPart2),
			Path1:           ad.Path1,
			Path2:           ad.Path2,
			FinalURLs:       ad.FinalURLs,
		})
	}
	return BingAdsResult{Ads: rows, TotalCount: len(rows)}, nil
}

// bingAdTexts collects an ad's texts from whichever fields its type uses.
func bingAdTexts(links []bingAssetLink, plain ...string) []BingAdText {
	var texts []BingAdText
	for _, link := range links {
		if link.Asset.Text != "" {
			texts = append(texts, BingAdText{Text: link.Asset.Text, PinnedTo: link.PinnedField})
		}
	}
	for _, text := range plain {
		if text != "" {
			texts = append(texts, BingAdText{Text: text})
		}
	}
	return texts
}

// --- CLI front-end ---

var bingAdsArgs BingAdsArgs

var bingAdsCmd = &cobra.Command{
	Use:   "ads",
	Short: "List the ads in an ad group with their text (metrics: `ads bing ad-performance`)",
	Args:  cobra.NoArgs,
	RunE: func(cmd *cobra.Command, _ []string) error {
		client, err := newBingClient(cmd.Context())
		if err != nil {
			return err
		}
		res, err := runBingAds(cmd.Context(), client, bingAdsArgs)
		if err != nil {
			return err
		}
		return printJSON(cmd.OutOrStdout(), res)
	},
}

func init() {
	addBingAccountFlag(bingAdsCmd, &bingAdsArgs.AccountID)
	bingAdsCmd.Flags().StringVar(&bingAdsArgs.AdGroupID, "ad-group-id", "", "ad group ID (required)")
	_ = bingAdsCmd.MarkFlagRequired("ad-group-id")
}
