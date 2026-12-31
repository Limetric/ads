package main

import "context"

// registerBingTools is the Bing platform's Platform.RegisterMCP hook: it
// resolves credentials into a client and registers every Bing tool.
func registerBingTools(ctx context.Context, reg *toolRegistrar) error {
	client, err := newBingClient(ctx)
	if err != nil {
		return err
	}
	addBingTools(reg, client)
	return nil
}

// addBingTools registers Bing's tools against an existing client. Each tool's
// input schema is derived by reflection from its Args struct, so the struct
// tags in tool_bing_*.go are the single source of truth for the schema.
//
// Names here are platform-local; the registrar prefixes them with `bing_`.
// Keep this list in sync with the CLI subcommands in bingPlatform.Commands.
//
// The descriptions carry more than a summary on purpose. An agent picking
// between platforms has to know that Bing's metrics arrive asynchronously and
// that its budgets are plain currency, not micros — those are the two places
// where assuming Google's behaviour produces a wrong answer rather than an
// error.
func addBingTools(reg *toolRegistrar, client *BingClient) {
	addTool(reg, client, "list_accounts",
		"List the Microsoft Advertising accounts this sign-in can reach.",
		runBingAccounts)

	addTool(reg, client, "account_info",
		"Show account details: name, currency code (which every Spend and bid figure for this account is denominated in), time zone, and status.",
		runBingAccountInfo)

	addTool(reg, client, "campaigns",
		"List campaigns with their settings: name, status, type, and daily or lifetime budget. Settings only — for spend and clicks use bing_campaign_performance.",
		runBingCampaigns)

	addTool(reg, client, "ad_groups",
		"List the ad groups in a campaign, with their status and default CPC bid.",
		runBingAdGroups)

	addTool(reg, client, "keywords",
		"List the keywords in an ad group, with their match type, status, and bid.",
		runBingKeywords)

	addTool(reg, client, "ads",
		"List the ads in an ad group: type, status, editorial status, headlines, descriptions, and final URLs. Content only — for spend and clicks use bing_ad_performance.",
		runBingAds)

	addTool(reg, client, "negative_keywords",
		"List the negative keywords set directly on a campaign, or on one of its ad groups. Negatives from shared lists are not included.",
		runBingNegativeKeywords)

	addTool(reg, client, "keyword_ideas",
		"Discover keyword ideas from seed keywords or a web page, with monthly searches, competition, and a suggested bid. Needs at least one location ID (190 is the United States). Microsoft covers the US, UK, Canada, Australia, France, and Germany, in English, French, and German.",
		runBingKeywordIdeas)

	addTool(reg, client, "campaign_performance",
		"Campaign spend, clicks, CTR, and conversions (defaults to the last 30 complete days). Microsoft generates reports asynchronously: this waits up to 45 seconds and then returns either rows or a job handle to fetch with bing_report_fetch.",
		runBingCampaignPerformance)

	addTool(reg, client, "keyword_performance",
		"Keyword spend, clicks, CTR, conversions, and quality score (defaults to the last 30 complete days). Returns rows, or a job handle to fetch with bing_report_fetch when the report takes longer than 45 seconds.",
		runBingKeywordPerformance)

	addTool(reg, client, "ad_performance",
		"Ad-level spend, clicks, CTR, and conversions (defaults to the last 30 complete days). Returns rows, or a job handle to fetch with bing_report_fetch when the report takes longer than 45 seconds.",
		runBingAdPerformance)

	addTool(reg, client, "search_terms",
		"What people searched for when ads showed, with the keyword each search matched, spend, clicks, and conversions (defaults to the last 30 complete days). Microsoft includes only searches with a significant number of clicks. Returns rows, or a job handle to fetch with bing_report_fetch when the report takes longer than 45 seconds.",
		runBingSearchTerms)

	addTool(reg, client, "report_fetch",
		"Collect the rows of a report queued earlier, by its job handle. Waits up to 45 seconds; if the report is still running the same handle comes back and can be fetched again.",
		runBingReportFetch)

	addTool(reg, client, "set_campaign_budget",
		"Set a campaign's daily budget, in the account's currency (NOT micros — Microsoft uses plain amounts). Returns a preview + confirm token; pass Confirm to apply.",
		runBingBudgetSet)

	addTool(reg, client, "draft_campaign",
		"Create a Search campaign, always paused. The budget is in the account's currency, not micros. Give location_ids, or it targets the whole world. Returns a preview + confirm token; pass Confirm to apply.",
		runBingDraftCampaign)

	addTool(reg, client, "create_ad_group",
		"Create an ad group in a campaign, always paused. Bids are in the account's currency, not micros. Returns a preview + confirm token; pass Confirm to apply.",
		runBingCreateAdGroup)

	addTool(reg, client, "draft_responsive_search_ad",
		"Create a responsive search ad (3-15 headlines, 2-4 descriptions), always paused. Returns a preview + confirm token; pass Confirm to apply.",
		runBingDraftResponsiveSearchAd)

	addTool(reg, client, "pause_entity",
		"Pause a campaign, ad group, ad, or keyword. Returns a preview + confirm token; pass Confirm to apply.",
		runBingPauseEntity)

	addTool(reg, client, "enable_entity",
		"Enable a campaign, ad group, ad, or keyword, so it can spend. Returns a preview + confirm token; pass Confirm to apply.",
		runBingEnableEntity)

	addTool(reg, client, "draft_keywords",
		"Add keywords to an ad group. They start active. Returns a preview + confirm token; pass Confirm to apply.",
		runBingDraftKeywords)

	addTool(reg, client, "remove_keywords",
		"Remove keywords from an ad group. DESTRUCTIVE: needs two confirmations.",
		runBingRemoveKeywords)

	addTool(reg, client, "update_keyword_bid",
		"Set or clear a keyword's own bid, in the account's currency (NOT micros). Returns a preview + confirm token; pass Confirm to apply.",
		runBingUpdateKeywordBid)

	addTool(reg, client, "add_negative_keywords",
		"Add exact or phrase negative keywords to a campaign or an ad group; Microsoft has no broad negatives. Returns a preview + confirm token; pass Confirm to apply.",
		runBingAddNegativeKeywords)

	addTool(reg, client, "remove_negative_keywords",
		"Remove negative keywords from a campaign or an ad group. DESTRUCTIVE: needs two confirmations.",
		runBingRemoveNegativeKeywords)
}

// The metric tools share one handler, parameterized by preset. MCP tool
// registration needs a func value per tool, so each preset gets a named wrapper
// rather than a closure built inline — the name is what shows up in a stack
// trace when a report fails.

func runBingCampaignPerformance(ctx context.Context, c *BingClient, args BingPerformanceArgs) (BingReportResult, error) {
	return runBingReportTool(ctx, c, bingCampaignPerformancePreset, args)
}

func runBingKeywordPerformance(ctx context.Context, c *BingClient, args BingPerformanceArgs) (BingReportResult, error) {
	return runBingReportTool(ctx, c, bingKeywordPerformancePreset, args)
}

func runBingAdPerformance(ctx context.Context, c *BingClient, args BingPerformanceArgs) (BingReportResult, error) {
	return runBingReportTool(ctx, c, bingAdPerformancePreset, args)
}

func runBingSearchTerms(ctx context.Context, c *BingClient, args BingPerformanceArgs) (BingReportResult, error) {
	return runBingReportTool(ctx, c, bingSearchTermsPreset, args)
}
