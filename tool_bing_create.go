package main

import (
	"context"
	"fmt"
	"strings"

	"github.com/spf13/cobra"
)

// Creating Search campaigns, ad groups, and responsive search ads. Everything
// here is created paused, and nothing takes a status: starting to spend is
// always a separate, confirmed step.

const (
	bingMaxCampaignName = 128
	bingMaxAdGroupName  = 256
	bingMaxAdPath       = 15
	// bingMaxLocations is Microsoft's limit on campaign criterions per request.
	bingMaxLocations = 100
)

// bingBiddingSchemes maps the strategies a new Search campaign can use to the
// "Type" Microsoft gives each one. The suffix on the last is not a typo.
//
// Target ROAS is not offered: the reference does not say whether TargetRoas is
// a ratio or a percentage, and guessing would misbid by a factor of 100.
var bingBiddingSchemes = map[string]string{
	"ENHANCED_CPC":              "EnhancedCpc",
	"MAXIMIZE_CLICKS":           "MaxClicks",
	"MAXIMIZE_CONVERSIONS":      "MaxConversions",
	"MAXIMIZE_CONVERSION_VALUE": "MaxConversionValueBiddingScheme",
}

// BingDraftCampaignArgs creates a Search campaign.
type BingDraftCampaignArgs struct {
	AccountID       string   `json:"account_id,omitempty" jsonschema:"the Microsoft Advertising account to create the campaign in; omit to use the configured default account"`
	Name            string   `json:"name" jsonschema:"the campaign name, at most 128 characters"`
	DailyBudget     float64  `json:"daily_budget" jsonschema:"the daily budget in the account's currency (not micros), e.g. 25.50"`
	Languages       []string `json:"languages" jsonschema:"the languages of the sites to advertise on, e.g. ['English'] or ['Dutch','English']"`
	LocationIDs     []string `json:"location_ids,omitempty" jsonschema:"Microsoft location IDs to show ads in, e.g. ['190'] for the United States; without any the campaign targets the whole world"`
	BiddingStrategy string   `json:"bidding_strategy,omitempty" jsonschema:"ENHANCED_CPC (default), MAXIMIZE_CLICKS, MAXIMIZE_CONVERSIONS, or MAXIMIZE_CONVERSION_VALUE; the last two need conversion tracking"`
	TargetCPA       float64  `json:"target_cpa,omitempty" jsonschema:"optional target cost per conversion in the account's currency; only with MAXIMIZE_CONVERSIONS"`
	TimeZone        string   `json:"time_zone,omitempty" jsonschema:"Microsoft time zone name, e.g. PacificTimeUSCanadaTijuana; defaults to the account's"`
	Confirm         string   `json:"confirm,omitempty" jsonschema:"a confirm token from a previous preview; omit to preview"`
}

func runBingDraftCampaign(ctx context.Context, c *BingClient, args BingDraftCampaignArgs) (WriteResult, error) {
	const tool = "draft_campaign"
	if res, done, err := beginBingWrite(ctx, c, tool, args.Confirm); done {
		return res, err
	}
	accountID, err := c.resolveAccountID(args.AccountID)
	if err != nil {
		return WriteResult{}, err
	}
	name, err := bingName("campaign name", args.Name, bingMaxCampaignName)
	if err != nil {
		return WriteResult{}, toolError(tool, err)
	}
	if args.DailyBudget <= 0 {
		return WriteResult{}, toolError(tool, fmt.Errorf("daily_budget must be positive (a plain currency amount, not micros)"))
	}
	if err := checkBudgetCap(args.DailyBudget, loadSafetyConfig()); err != nil {
		return WriteResult{}, toolError(tool, err)
	}
	if len(args.Languages) == 0 {
		return WriteResult{}, toolError(tool, fmt.Errorf("at least one language is required, e.g. English"))
	}
	strategy := strings.ToUpper(strings.TrimSpace(args.BiddingStrategy))
	if strategy == "" {
		strategy = "ENHANCED_CPC"
	}
	schemeType, ok := bingBiddingSchemes[strategy]
	if !ok {
		return WriteResult{}, toolError(tool, fmt.Errorf("invalid bidding strategy %q: must be ENHANCED_CPC, MAXIMIZE_CLICKS, MAXIMIZE_CONVERSIONS, or MAXIMIZE_CONVERSION_VALUE", args.BiddingStrategy))
	}
	scheme := map[string]any{"Type": schemeType}
	bidding := strategy
	switch {
	case args.TargetCPA < 0:
		return WriteResult{}, toolError(tool, fmt.Errorf("target_cpa must be positive"))
	case args.TargetCPA > 0 && strategy != "MAXIMIZE_CONVERSIONS":
		return WriteResult{}, toolError(tool, fmt.Errorf("target_cpa needs bidding_strategy MAXIMIZE_CONVERSIONS"))
	case args.TargetCPA > 0:
		scheme["TargetCpa"] = args.TargetCPA
		bidding += fmt.Sprintf(" with a target of %.2f per conversion", args.TargetCPA)
	}
	if len(args.LocationIDs) > bingMaxLocations {
		return WriteResult{}, toolError(tool, fmt.Errorf("%d locations given — at most %d per campaign here", len(args.LocationIDs), bingMaxLocations))
	}
	var criterions []any
	for _, value := range args.LocationIDs {
		id, err := bingEntityID("location_ids", value)
		if err != nil {
			return WriteResult{}, toolError(tool, err)
		}
		// CampaignId is filled in once the campaign exists.
		criterions = append(criterions, map[string]any{
			"Type":         "BiddableCampaignCriterion",
			"Criterion":    map[string]any{"Type": "LocationCriterion", "LocationId": id},
			"CriterionBid": map[string]any{"Type": "BidMultiplier", "Multiplier": 0},
		})
	}
	timeZone := strings.TrimSpace(args.TimeZone)
	if timeZone == "" {
		account, err := c.GetAccount(ctx, accountID)
		if err != nil {
			return WriteResult{}, toolError(tool, fmt.Errorf("could not read the account's time zone — pass time_zone to skip this: %w", err))
		}
		if timeZone = account.TimeZone; timeZone == "" {
			return WriteResult{}, toolError(tool, fmt.Errorf("the account has no time zone set — pass time_zone"))
		}
	}

	operations := []any{map[string]any{
		"AccountId": accountID,
		"Campaigns": []any{map[string]any{
			"Name":          name,
			"CampaignType":  "Search",
			"Status":        bingStatusPaused,
			"BudgetType":    "DailyBudgetStandard",
			"DailyBudget":   args.DailyBudget,
			"TimeZone":      timeZone,
			"Languages":     args.Languages,
			"BiddingScheme": scheme,
		}},
	}}
	locations := "WARNING: no locations given, so this campaign targets the WHOLE WORLD"
	if len(criterions) > 0 {
		operations = append(operations, map[string]any{"CriterionType": "Targets", "CampaignCriterions": criterions})
		locations = "Locations: " + strings.Join(args.LocationIDs, ", ")
	}
	res, err := previewBingWrite(pendingWrite{
		Tool:       tool,
		CustomerID: accountID,
		Summary: fmt.Sprintf("Create paused Search campaign %q with a daily budget of %.2f (account currency)\nBidding: %s\nLanguages: %s\n%s\nTime zone: %s",
			name, args.DailyBudget, bidding, strings.Join(args.Languages, ", "), locations, timeZone),
		Dispatch:      dispatchBingCreateCampaign,
		Operations:    operations,
		BudgetAmounts: []float64{args.DailyBudget},
	})
	return bingCreatedPaused(res, err, "campaign", "<campaign_id>")
}

// bingCreatedPaused annotates a creation preview with how to start the entity.
func bingCreatedPaused(res WriteResult, err error, entityType, entityID string) (WriteResult, error) {
	if err != nil {
		return WriteResult{}, err
	}
	res.StatusAfterApply = bingStatusPaused
	res.NextActionHint = bingEnableHint(entityType, entityID)
	return res, nil
}

// bingName validates the name of something about to be created.
func bingName(kind, name string, limit int) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return "", fmt.Errorf("%s is required", kind)
	}
	return name, charLimit(kind, name, limit)
}

// BingCreateAdGroupArgs creates an ad group in a campaign.
type BingCreateAdGroupArgs struct {
	AccountID  string  `json:"account_id,omitempty" jsonschema:"the Microsoft Advertising account that owns the campaign; omit to use the configured default account"`
	CampaignID string  `json:"campaign_id" jsonschema:"the campaign to create the ad group in"`
	Name       string  `json:"name" jsonschema:"the ad group name, at most 256 characters"`
	CpcBid     float64 `json:"cpc_bid,omitempty" jsonschema:"default bid in the account's currency (not micros); omitted, Microsoft uses the lowest bid it allows"`
	Language   string  `json:"language,omitempty" jsonschema:"ad language, e.g. English; only needed when the campaign sets no languages"`
	Confirm    string  `json:"confirm,omitempty" jsonschema:"a confirm token from a previous preview; omit to preview"`
}

func runBingCreateAdGroup(ctx context.Context, c *BingClient, args BingCreateAdGroupArgs) (WriteResult, error) {
	const tool = "create_ad_group"
	if res, done, err := beginBingWrite(ctx, c, tool, args.Confirm); done {
		return res, err
	}
	accountID, err := c.resolveAccountID(args.AccountID)
	if err != nil {
		return WriteResult{}, err
	}
	campaignID, err := bingEntityID("campaign_id", args.CampaignID)
	if err != nil {
		return WriteResult{}, err
	}
	name, err := bingName("ad group name", args.Name, bingMaxAdGroupName)
	if err != nil {
		return WriteResult{}, toolError(tool, err)
	}
	if args.CpcBid < 0 {
		return WriteResult{}, toolError(tool, fmt.Errorf("cpc_bid must be positive"))
	}
	campaign, err := c.GetCampaign(ctx, accountID, campaignID)
	if err != nil {
		return WriteResult{}, toolError(tool, err)
	}
	if campaign == nil {
		return WriteResult{}, toolError(tool, fmt.Errorf("campaign %s was not found in account %s", campaignID, accountID))
	}
	language := strings.TrimSpace(args.Language)
	if language == "" && len(campaign.Languages) == 0 {
		return WriteResult{}, toolError(tool, fmt.Errorf("campaign %q sets no languages, so the ad group needs one — pass language, e.g. English", campaign.Name))
	}
	adGroup := map[string]any{"Name": name, "Status": bingStatusPaused}
	bid := "the lowest bid Microsoft allows"
	if args.CpcBid > 0 {
		adGroup["CpcBid"] = map[string]any{"Amount": args.CpcBid}
		bid = fmt.Sprintf("%.2f (account currency)", args.CpcBid)
	}
	if language != "" {
		adGroup["Language"] = language
	}
	res, err := previewBingWrite(pendingWrite{
		Tool:       tool,
		CustomerID: accountID,
		Summary:    fmt.Sprintf("Create paused ad group %q in campaign %q (%s)\nDefault bid: %s", name, campaign.Name, campaignID, bid),
		Dispatch:   dispatchBingCreateAdGroup,
		Operations: []any{map[string]any{"CampaignId": campaignID, "AdGroups": []any{adGroup}}},
	})
	return bingCreatedPaused(res, err, "ad_group", campaignID+"~<ad_group_id>")
}

// BingDraftRsaArgs creates a responsive search ad.
type BingDraftRsaArgs struct {
	AccountID    string   `json:"account_id,omitempty" jsonschema:"the Microsoft Advertising account that owns the ad group; omit to use the configured default account"`
	AdGroupID    string   `json:"ad_group_id" jsonschema:"the ad group to create the ad in"`
	Headlines    []string `json:"headlines" jsonschema:"3-15 headlines, each at most 30 characters"`
	Descriptions []string `json:"descriptions" jsonschema:"2-4 descriptions, each at most 90 characters"`
	FinalURL     string   `json:"final_url" jsonschema:"the landing page, starting with http:// or https://"`
	Path1        string   `json:"path1,omitempty" jsonschema:"optional first display path segment, at most 15 characters"`
	Path2        string   `json:"path2,omitempty" jsonschema:"optional second display path segment, at most 15 characters; needs path1"`
	Confirm      string   `json:"confirm,omitempty" jsonschema:"a confirm token from a previous preview; omit to preview"`
}

func runBingDraftResponsiveSearchAd(ctx context.Context, c *BingClient, args BingDraftRsaArgs) (WriteResult, error) {
	const tool = "draft_responsive_search_ad"
	if res, done, err := beginBingWrite(ctx, c, tool, args.Confirm); done {
		return res, err
	}
	accountID, err := c.resolveAccountID(args.AccountID)
	if err != nil {
		return WriteResult{}, err
	}
	adGroupID, err := bingEntityID("ad_group_id", args.AdGroupID)
	if err != nil {
		return WriteResult{}, err
	}
	if err := validateBingRsa(args); err != nil {
		return WriteResult{}, toolError(tool, err)
	}
	ad := map[string]any{
		"Type":         "ResponsiveSearch",
		"Status":       bingStatusPaused,
		"FinalUrls":    []string{args.FinalURL},
		"Headlines":    bingTextAssets(args.Headlines),
		"Descriptions": bingTextAssets(args.Descriptions),
	}
	displayPath := ""
	if args.Path1 != "" {
		ad["Path1"] = args.Path1
		displayPath = "\nDisplay path: " + args.Path1
	}
	if args.Path2 != "" {
		ad["Path2"] = args.Path2
		displayPath += "/" + args.Path2
	}
	res, err := previewBingWrite(pendingWrite{
		Tool:       tool,
		CustomerID: accountID,
		Summary: fmt.Sprintf("Create paused responsive search ad in ad group %s\nHeadlines: %s\nDescriptions: %s\nLanding page: %s%s",
			adGroupID, strings.Join(args.Headlines, " | "), strings.Join(args.Descriptions, " | "), args.FinalURL, displayPath),
		Dispatch:   dispatchBingCreateAd,
		Operations: []any{map[string]any{"AdGroupId": adGroupID, "Ads": []any{ad}}},
	})
	return bingCreatedPaused(res, err, "ad", adGroupID+"~<ad_id>")
}

// validateBingRsa checks an ad against Microsoft's limits, which for text match
// Google's.
func validateBingRsa(args BingDraftRsaArgs) error {
	if n := len(args.Headlines); n < 3 || n > 15 {
		return fmt.Errorf("a responsive search ad needs 3-15 headlines, got %d", n)
	}
	if n := len(args.Descriptions); n < 2 || n > 4 {
		return fmt.Errorf("a responsive search ad needs 2-4 descriptions, got %d", n)
	}
	for _, headline := range args.Headlines {
		if strings.TrimSpace(headline) == "" {
			return fmt.Errorf("headlines cannot be empty")
		}
		if err := validateHeadline(headline); err != nil {
			return err
		}
	}
	for _, description := range args.Descriptions {
		if strings.TrimSpace(description) == "" {
			return fmt.Errorf("descriptions cannot be empty")
		}
		if err := validateDescription(description); err != nil {
			return err
		}
	}
	if !strings.HasPrefix(args.FinalURL, "https://") && !strings.HasPrefix(args.FinalURL, "http://") {
		return fmt.Errorf("final_url must start with http:// or https://, got %q", args.FinalURL)
	}
	if args.Path2 != "" && args.Path1 == "" {
		return fmt.Errorf("path2 needs path1")
	}
	for _, path := range []string{args.Path1, args.Path2} {
		if strings.Contains(path, "/") {
			return fmt.Errorf("path %q cannot contain a slash", path)
		}
		if err := charLimit("path", path, bingMaxAdPath); err != nil {
			return err
		}
	}
	return nil
}

// bingTextAssets wraps each text as an asset linked to an ad.
func bingTextAssets(texts []string) []any {
	links := make([]any, len(texts))
	for i, text := range texts {
		links[i] = map[string]any{"Asset": map[string]any{"Type": "TextAsset", "Text": text}}
	}
	return links
}

// --- CLI front-end ---

var (
	bingDraftCampaignArgs BingDraftCampaignArgs
	bingCreateAdGroupArgs BingCreateAdGroupArgs
	bingDraftRsaArgs      BingDraftRsaArgs

	bingCampaignCmd = &cobra.Command{Use: "campaign", Short: "Create campaigns"}
	bingAdGroupCmd  = &cobra.Command{Use: "adgroup", Short: "Create ad groups"}
	bingAdCmd       = &cobra.Command{Use: "ad", Short: "Create ads"}
)

func init() {
	campaign := bingWriteCmd("create", "Create a paused Search campaign", &bingDraftCampaignArgs, runBingDraftCampaign)
	addBingWriteFlags(campaign, &bingDraftCampaignArgs.AccountID, &bingDraftCampaignArgs.Confirm)
	flags := campaign.Flags()
	flags.StringVar(&bingDraftCampaignArgs.Name, "name", "", "campaign name (required)")
	flags.Float64Var(&bingDraftCampaignArgs.DailyBudget, "daily-budget", 0, "daily budget in the account's currency (required)")
	flags.StringSliceVar(&bingDraftCampaignArgs.Languages, "language", nil, "language, e.g. English (repeatable, required)")
	flags.StringSliceVar(&bingDraftCampaignArgs.LocationIDs, "location-id", nil, "Microsoft location ID, e.g. 190 for the United States (repeatable; without any the campaign targets the whole world)")
	flags.StringVar(&bingDraftCampaignArgs.BiddingStrategy, "bidding-strategy", "", "ENHANCED_CPC (default), MAXIMIZE_CLICKS, MAXIMIZE_CONVERSIONS, or MAXIMIZE_CONVERSION_VALUE")
	flags.Float64Var(&bingDraftCampaignArgs.TargetCPA, "target-cpa", 0, "target cost per conversion, with MAXIMIZE_CONVERSIONS")
	flags.StringVar(&bingDraftCampaignArgs.TimeZone, "time-zone", "", "Microsoft time zone name (defaults to the account's)")
	for _, name := range []string{"name", "daily-budget", "language"} {
		_ = campaign.MarkFlagRequired(name)
	}
	bingCampaignCmd.AddCommand(campaign)

	adGroup := bingWriteCmd("create", "Create a paused ad group", &bingCreateAdGroupArgs, runBingCreateAdGroup)
	addBingWriteFlags(adGroup, &bingCreateAdGroupArgs.AccountID, &bingCreateAdGroupArgs.Confirm)
	flags = adGroup.Flags()
	flags.StringVar(&bingCreateAdGroupArgs.CampaignID, "campaign-id", "", "campaign ID (required)")
	flags.StringVar(&bingCreateAdGroupArgs.Name, "name", "", "ad group name (required)")
	flags.Float64Var(&bingCreateAdGroupArgs.CpcBid, "cpc-bid", 0, "default bid in the account's currency")
	flags.StringVar(&bingCreateAdGroupArgs.Language, "language", "", "ad language, when the campaign sets none")
	_ = adGroup.MarkFlagRequired("campaign-id")
	_ = adGroup.MarkFlagRequired("name")
	bingAdGroupCmd.AddCommand(adGroup)

	rsa := bingWriteCmd("draft-rsa", "Create a paused responsive search ad", &bingDraftRsaArgs, runBingDraftResponsiveSearchAd)
	addBingWriteFlags(rsa, &bingDraftRsaArgs.AccountID, &bingDraftRsaArgs.Confirm)
	flags = rsa.Flags()
	flags.StringVar(&bingDraftRsaArgs.AdGroupID, "ad-group-id", "", "ad group ID (required)")
	flags.StringArrayVar(&bingDraftRsaArgs.Headlines, "headline", nil, "headline, at most 30 characters (repeat 3-15 times)")
	flags.StringArrayVar(&bingDraftRsaArgs.Descriptions, "description", nil, "description, at most 90 characters (repeat 2-4 times)")
	flags.StringVar(&bingDraftRsaArgs.FinalURL, "final-url", "", "landing page URL (required)")
	flags.StringVar(&bingDraftRsaArgs.Path1, "path1", "", "first display path segment")
	flags.StringVar(&bingDraftRsaArgs.Path2, "path2", "", "second display path segment")
	for _, name := range []string{"ad-group-id", "headline", "description", "final-url"} {
		_ = rsa.MarkFlagRequired(name)
	}
	bingAdCmd.AddCommand(rsa)
}
