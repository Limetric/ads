package main

import (
	"context"
	"fmt"
	"strings"

	"github.com/spf13/cobra"
)

// Keyword writes: add, remove, and bid, plus adding and removing negatives.

const (
	// bingMaxKeywordsPerWrite is Microsoft's limit per request for keywords.
	// Negatives allow far more, but a preview nobody can read protects nobody.
	bingMaxKeywordsPerWrite = 1000
	bingMaxKeywordLength    = 100
)

// bingMatchType spells a match type the way Microsoft does.
func bingMatchType(matchType string, allowed ...string) (string, error) {
	for _, known := range allowed {
		if strings.EqualFold(strings.TrimSpace(matchType), known) {
			return known, nil
		}
	}
	return "", fmt.Errorf("invalid match type %q: must be %s", matchType, strings.ToUpper(strings.Join(allowed, " or ")))
}

// bingKeywordText validates one keyword's text.
func bingKeywordText(text string) (string, error) {
	text = strings.TrimSpace(text)
	if text == "" {
		return "", fmt.Errorf("keyword text cannot be empty")
	}
	return text, charLimit("keyword", text, bingMaxKeywordLength)
}

// checkBingBatch bounds how many keywords one write may name.
func checkBingBatch(n int) error {
	if n == 0 {
		return fmt.Errorf("at least one keyword is required")
	}
	if n > bingMaxKeywordsPerWrite {
		return fmt.Errorf("%d keywords given — at most %d per call", n, bingMaxKeywordsPerWrite)
	}
	return nil
}

// BingDraftKeywordsArgs adds keywords to an ad group.
type BingDraftKeywordsArgs struct {
	AccountID string                 `json:"account_id,omitempty" jsonschema:"the Microsoft Advertising account that owns the ad group; omit to use the configured default account"`
	AdGroupID string                 `json:"ad_group_id" jsonschema:"the ad group to add keywords to"`
	Keywords  []KeywordWithMatchType `json:"keywords" jsonschema:"the keywords to add, each with a match type"`
	Confirm   string                 `json:"confirm,omitempty" jsonschema:"a confirm token from a previous preview; omit to preview"`
}

func runBingDraftKeywords(ctx context.Context, c *BingClient, args BingDraftKeywordsArgs) (WriteResult, error) {
	const tool = "draft_keywords"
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
	if err := checkBingBatch(len(args.Keywords)); err != nil {
		return WriteResult{}, toolError(tool, err)
	}
	var keywords []any
	var lines strings.Builder
	for _, keyword := range args.Keywords {
		text, err := bingKeywordText(keyword.Text)
		if err != nil {
			return WriteResult{}, toolError(tool, err)
		}
		matchType, err := bingMatchType(keyword.MatchType, "Exact", "Phrase", "Broad")
		if err != nil {
			return WriteResult{}, toolError(tool, err)
		}
		keywords = append(keywords, map[string]any{"Text": text, "MatchType": matchType})
		fmt.Fprintf(&lines, "\n  %s (%s)", text, matchType)
	}
	return previewBingWrite(pendingWrite{
		Tool:       tool,
		CustomerID: accountID,
		Summary:    fmt.Sprintf("Add %d keyword(s) to ad group %s. They start active, at the ad group's default bid:%s", len(keywords), adGroupID, lines.String()),
		Dispatch:   dispatchBingAddKeywords,
		Operations: []any{map[string]any{"AdGroupId": adGroupID, "Keywords": keywords}},
	})
}

// BingRemoveKeywordsArgs deletes keywords from an ad group.
type BingRemoveKeywordsArgs struct {
	AccountID  string   `json:"account_id,omitempty" jsonschema:"the Microsoft Advertising account that owns the ad group; omit to use the configured default account"`
	AdGroupID  string   `json:"ad_group_id" jsonschema:"the ad group the keywords are in"`
	KeywordIDs []string `json:"keyword_ids" jsonschema:"the IDs of the keywords to remove (from bing_keywords)"`
	Confirm    string   `json:"confirm,omitempty" jsonschema:"a confirm token from a previous preview; omit to preview"`
}

func runBingRemoveKeywords(ctx context.Context, c *BingClient, args BingRemoveKeywordsArgs) (WriteResult, error) {
	const tool = "remove_keywords"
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
	ids, err := bingKeywordIDs("keyword_ids", args.KeywordIDs)
	if err != nil {
		return WriteResult{}, toolError(tool, err)
	}
	keywords, err := c.ListKeywords(ctx, accountID, adGroupID)
	if err != nil {
		return WriteResult{}, toolError(tool, err)
	}
	names := make(map[string]string, len(keywords))
	for _, keyword := range keywords {
		names[keyword.ID] = fmt.Sprintf("%s (%s)", keyword.Text, keyword.MatchType)
	}
	list, err := bingRemovalList(ids, names, "ad group "+adGroupID)
	if err != nil {
		return WriteResult{}, toolError(tool, err)
	}
	return previewBingWrite(pendingWrite{
		Tool:           tool,
		CustomerID:     accountID,
		Summary:        fmt.Sprintf("REMOVE %d keyword(s) from ad group %s — cannot be undone:%s", len(ids), adGroupID, list),
		Dispatch:       dispatchBingDeleteKeywords,
		Operations:     []any{map[string]any{"AdGroupId": adGroupID, "KeywordIds": ids}},
		RequiresDouble: requiresDoubleConfirmation(tool, nil, nil),
	})
}

// bingKeywordIDs validates a list of IDs and drops repeats.
func bingKeywordIDs(field string, values []string) ([]string, error) {
	if err := checkBingBatch(len(values)); err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	var ids []string
	for _, value := range values {
		id, err := bingEntityID(field, value)
		if err != nil {
			return nil, err
		}
		if !seen[id] {
			seen[id] = true
			ids = append(ids, id)
		}
	}
	return ids, nil
}

// bingRemovalList names what is about to be removed, and fails on an ID that is
// not there.
func bingRemovalList(ids []string, names map[string]string, where string) (string, error) {
	var lines strings.Builder
	for _, id := range ids {
		name, ok := names[id]
		if !ok {
			return "", fmt.Errorf("%s has no keyword with ID %s", where, id)
		}
		fmt.Fprintf(&lines, "\n  %s: %s", id, name)
	}
	return lines.String(), nil
}

// BingUpdateKeywordBidArgs changes or clears one keyword's own bid.
type BingUpdateKeywordBidArgs struct {
	AccountID  string  `json:"account_id,omitempty" jsonschema:"the Microsoft Advertising account that owns the keyword; omit to use the configured default account"`
	AdGroupID  string  `json:"ad_group_id" jsonschema:"the ad group the keyword is in"`
	CampaignID string  `json:"campaign_id,omitempty" jsonschema:"the campaign the ad group is in; required when the keyword has no bid of its own, or with clear_bid, to read the ad group's default bid"`
	KeywordID  string  `json:"keyword_id" jsonschema:"the keyword whose bid to change"`
	NewBid     float64 `json:"new_bid,omitempty" jsonschema:"the new bid in the account's currency (not micros), e.g. 1.25; required unless clear_bid is set"`
	ClearBid   bool    `json:"clear_bid,omitempty" jsonschema:"remove the keyword's own bid so the ad group's default applies; cannot be combined with new_bid"`
	Confirm    string  `json:"confirm,omitempty" jsonschema:"a confirm token from a previous preview; omit to preview"`
}

func runBingUpdateKeywordBid(ctx context.Context, c *BingClient, args BingUpdateKeywordBidArgs) (WriteResult, error) {
	const tool = "update_keyword_bid"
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
	keywordID, err := bingEntityID("keyword_id", args.KeywordID)
	if err != nil {
		return WriteResult{}, err
	}
	if args.ClearBid && args.NewBid != 0 {
		return WriteResult{}, toolError(tool, fmt.Errorf("clear_bid cannot be combined with new_bid"))
	}
	if !args.ClearBid && args.NewBid <= 0 {
		return WriteResult{}, toolError(tool, fmt.Errorf("new_bid must be positive, in the account's currency — or set clear_bid to use the ad group's default"))
	}
	keyword, err := c.getKeyword(ctx, accountID, adGroupID, keywordID)
	if err != nil {
		return WriteResult{}, toolError(tool, err)
	}
	own := 0.0
	now := "no bid of its own"
	if bid := keyword.Bid.value(); bid != nil && *bid > 0 {
		own, now = *bid, fmt.Sprintf("%.2f", *bid)
	}
	// change holds the bids in effect: without its own bid, a keyword uses the
	// ad group's default. That is read from the service, never taken from the
	// caller, because the increase limit is only as good as its baseline.
	change := bidChange{From: own, To: args.NewBid}
	if own == 0 || args.ClearBid {
		inherited, err := c.adGroupDefaultBid(ctx, accountID, args.CampaignID, adGroupID)
		if err != nil {
			return WriteResult{}, toolError(tool, fmt.Errorf("could not check the size of the bid change: %w", err))
		}
		if own == 0 {
			change.From = inherited
			now = fmt.Sprintf("the ad group's default of %.2f", inherited)
		}
		if args.ClearBid {
			change.To = inherited
		}
	}
	if err := revalidateBidChange(&change, loadSafetyConfig()); err != nil {
		return WriteResult{}, toolError(tool, err)
	}
	var amount any = args.NewBid
	summary := fmt.Sprintf("Set the bid of keyword %q (%s) to %.2f, now %s (account currency)", keyword.Text, keywordID, args.NewBid, now)
	if args.ClearBid {
		// A null amount is how Microsoft removes a keyword's own bid.
		amount = nil
		summary = fmt.Sprintf("Clear the bid of keyword %q (%s), now %s, so the ad group's default of %.2f applies (account currency)", keyword.Text, keywordID, now, change.To)
	}
	update := map[string]any{"Id": keywordID, "Bid": map[string]any{"Amount": amount}}
	return previewBingWrite(pendingWrite{
		Tool:       tool,
		CustomerID: accountID,
		Summary:    summary,
		Dispatch:   dispatchBingUpdateKeywords,
		Operations: []any{map[string]any{"AdGroupId": adGroupID, "Keywords": []any{update}}},
		BidChange:  &change,
	})
}

// adGroupDefaultBid returns the bid that keywords without their own bid use.
// Microsoft only looks ad groups up through their campaign.
func (c *BingClient) adGroupDefaultBid(ctx context.Context, accountID, campaignID, adGroupID string) (float64, error) {
	if campaignID == "" {
		return 0, fmt.Errorf("pass campaign_id, so the ad group's default bid can be read")
	}
	campaignID, err := bingEntityID("campaign_id", campaignID)
	if err != nil {
		return 0, err
	}
	adGroups, err := c.ListAdGroups(ctx, accountID, campaignID)
	if err != nil {
		return 0, err
	}
	for _, adGroup := range adGroups {
		if adGroup.ID != adGroupID {
			continue
		}
		if bid := adGroup.CpcBid.value(); bid != nil && *bid > 0 {
			return *bid, nil
		}
		return 0, fmt.Errorf("ad group %s has no default bid — set one in the Microsoft Advertising UI first", adGroupID)
	}
	return 0, fmt.Errorf("ad group %s was not found in campaign %s", adGroupID, campaignID)
}

// BingAddNegativeKeywordsArgs adds negatives to a campaign or ad group.
type BingAddNegativeKeywordsArgs struct {
	AccountID  string   `json:"account_id,omitempty" jsonschema:"the Microsoft Advertising account that owns the campaign; omit to use the configured default account"`
	CampaignID string   `json:"campaign_id,omitempty" jsonschema:"add the negatives to this campaign; give this or ad_group_id, not both"`
	AdGroupID  string   `json:"ad_group_id,omitempty" jsonschema:"add the negatives to this ad group; give this or campaign_id, not both"`
	Keywords   []string `json:"keywords" jsonschema:"the negative keyword texts"`
	MatchType  string   `json:"match_type" jsonschema:"EXACT or PHRASE; Microsoft has no broad negatives"`
	Confirm    string   `json:"confirm,omitempty" jsonschema:"a confirm token from a previous preview; omit to preview"`
}

func runBingAddNegativeKeywords(ctx context.Context, c *BingClient, args BingAddNegativeKeywordsArgs) (WriteResult, error) {
	const tool = "add_negative_keywords"
	if res, done, err := beginBingWrite(ctx, c, tool, args.Confirm); done {
		return res, err
	}
	accountID, err := c.resolveAccountID(args.AccountID)
	if err != nil {
		return WriteResult{}, err
	}
	if (args.CampaignID == "") == (args.AdGroupID == "") {
		return WriteResult{}, toolError(tool, fmt.Errorf("give either campaign_id or ad_group_id"))
	}
	entityType, label, field, value := bingEntityCampaign, "campaign", "campaign_id", args.CampaignID
	if args.AdGroupID != "" {
		entityType, label, field, value = bingEntityAdGroup, "ad group", "ad_group_id", args.AdGroupID
	}
	entityID, err := bingEntityID(field, value)
	if err != nil {
		return WriteResult{}, err
	}
	if err := checkBingBatch(len(args.Keywords)); err != nil {
		return WriteResult{}, toolError(tool, err)
	}
	matchType, err := bingMatchType(args.MatchType, "Exact", "Phrase")
	if err != nil {
		return WriteResult{}, toolError(tool, fmt.Errorf("%w — Microsoft has no broad negatives", err))
	}
	var negatives []any
	var lines strings.Builder
	for _, keyword := range args.Keywords {
		text, err := bingKeywordText(keyword)
		if err != nil {
			return WriteResult{}, toolError(tool, err)
		}
		negatives = append(negatives, map[string]any{"Text": text, "MatchType": matchType})
		fmt.Fprintf(&lines, "\n  %s", text)
	}
	return previewBingWrite(pendingWrite{
		Tool:       tool,
		CustomerID: accountID,
		Summary:    fmt.Sprintf("Add %d %s negative keyword(s) to %s %s:%s", len(negatives), strings.ToLower(matchType), label, entityID, lines.String()),
		Dispatch:   dispatchBingAddNegatives,
		Operations: []any{bingNegativesBody(entityType, entityID, negatives)},
	})
}

// bingNegativesBody is the request that adds or deletes one entity's negatives.
func bingNegativesBody(entityType, entityID string, negatives []any) map[string]any {
	return map[string]any{"EntityNegativeKeywords": []any{map[string]any{
		"EntityId": entityID, "EntityType": entityType, "NegativeKeywords": negatives,
	}}}
}

// BingRemoveNegativeKeywordsArgs deletes negatives from a campaign or ad group.
type BingRemoveNegativeKeywordsArgs struct {
	AccountID          string   `json:"account_id,omitempty" jsonschema:"the Microsoft Advertising account that owns the campaign; omit to use the configured default account"`
	CampaignID         string   `json:"campaign_id" jsonschema:"the campaign the negatives are on, or the campaign the ad group belongs to"`
	AdGroupID          string   `json:"ad_group_id,omitempty" jsonschema:"remove this ad group's negatives instead of the campaign's"`
	NegativeKeywordIDs []string `json:"negative_keyword_ids" jsonschema:"the IDs of the negatives to remove (from bing_negative_keywords)"`
	Confirm            string   `json:"confirm,omitempty" jsonschema:"a confirm token from a previous preview; omit to preview"`
}

func runBingRemoveNegativeKeywords(ctx context.Context, c *BingClient, args BingRemoveNegativeKeywordsArgs) (WriteResult, error) {
	const tool = "remove_negative_keywords"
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
	entityType, entityID, adGroupID, where := bingEntityCampaign, campaignID, "", "campaign "+campaignID
	if args.AdGroupID != "" {
		if adGroupID, err = bingEntityID("ad_group_id", args.AdGroupID); err != nil {
			return WriteResult{}, err
		}
		entityType, entityID, where = bingEntityAdGroup, adGroupID, "ad group "+adGroupID
	}
	ids, err := bingKeywordIDs("negative_keyword_ids", args.NegativeKeywordIDs)
	if err != nil {
		return WriteResult{}, toolError(tool, err)
	}
	negatives, err := c.ListNegativeKeywords(ctx, accountID, campaignID, adGroupID)
	if err != nil {
		return WriteResult{}, toolError(tool, err)
	}
	names := make(map[string]string, len(negatives))
	for _, negative := range negatives {
		names[negative.ID] = fmt.Sprintf("%s (%s)", negative.Text, negative.MatchType)
	}
	list, err := bingRemovalList(ids, names, where)
	if err != nil {
		return WriteResult{}, toolError(tool, err)
	}
	var removals []any
	for _, id := range ids {
		removals = append(removals, map[string]any{"Id": id})
	}
	return previewBingWrite(pendingWrite{
		Tool:           tool,
		CustomerID:     accountID,
		Summary:        fmt.Sprintf("REMOVE %d negative keyword(s) from %s, so ads can show for these searches again:%s", len(ids), where, list),
		Dispatch:       dispatchBingDeleteNegatives,
		Operations:     []any{bingNegativesBody(entityType, entityID, removals)},
		RequiresDouble: requiresDoubleConfirmation(tool, nil, nil),
	})
}

// --- CLI front-end ---

var (
	bingAddKeywordsArgs     BingDraftKeywordsArgs
	bingAddKeywordValues    []string
	bingRemoveKeywordsArgs  BingRemoveKeywordsArgs
	bingKeywordBidArgs      BingUpdateKeywordBidArgs
	bingAddNegativesArgs    BingAddNegativeKeywordsArgs
	bingRemoveNegativesArgs BingRemoveNegativeKeywordsArgs
)

var bingBiddingCmd = &cobra.Command{
	Use:   "bidding",
	Short: "Manage keyword bids",
}

func init() {
	add := bingWriteCmd("add", "Add keywords to an ad group", &bingAddKeywordsArgs,
		func(ctx context.Context, c *BingClient, args BingDraftKeywordsArgs) (WriteResult, error) {
			for _, value := range bingAddKeywordValues {
				args.Keywords = append(args.Keywords, parseKeywordFlag(value))
			}
			return runBingDraftKeywords(ctx, c, args)
		})
	addBingWriteFlags(add, &bingAddKeywordsArgs.AccountID, &bingAddKeywordsArgs.Confirm)
	add.Flags().StringVar(&bingAddKeywordsArgs.AdGroupID, "ad-group-id", "", "ad group ID (required)")
	add.Flags().StringArrayVar(&bingAddKeywordValues, "keyword", nil, "keyword as text|MATCHTYPE (repeatable, match type defaults to BROAD)")
	_ = add.MarkFlagRequired("ad-group-id")
	_ = add.MarkFlagRequired("keyword")

	remove := bingWriteCmd("remove", "Remove keywords from an ad group", &bingRemoveKeywordsArgs, runBingRemoveKeywords)
	addBingWriteFlags(remove, &bingRemoveKeywordsArgs.AccountID, &bingRemoveKeywordsArgs.Confirm)
	remove.Flags().StringVar(&bingRemoveKeywordsArgs.AdGroupID, "ad-group-id", "", "ad group ID (required)")
	remove.Flags().StringSliceVar(&bingRemoveKeywordsArgs.KeywordIDs, "keyword-id", nil, "keyword ID (repeatable, required)")
	_ = remove.MarkFlagRequired("ad-group-id")
	_ = remove.MarkFlagRequired("keyword-id")
	bingKeywordsCmd.AddCommand(add, remove)

	bid := bingWriteCmd("set-keyword-bid", "Set or clear a keyword's own bid", &bingKeywordBidArgs, runBingUpdateKeywordBid)
	addBingWriteFlags(bid, &bingKeywordBidArgs.AccountID, &bingKeywordBidArgs.Confirm)
	bid.Flags().StringVar(&bingKeywordBidArgs.AdGroupID, "ad-group-id", "", "ad group ID (required)")
	bid.Flags().StringVar(&bingKeywordBidArgs.KeywordID, "keyword-id", "", "keyword ID (required)")
	bid.Flags().Float64Var(&bingKeywordBidArgs.NewBid, "new-bid", 0, "new bid in the account's currency")
	bid.Flags().BoolVar(&bingKeywordBidArgs.ClearBid, "clear-bid", false, "remove the keyword's own bid so the ad group's default applies")
	bid.Flags().StringVar(&bingKeywordBidArgs.CampaignID, "campaign-id", "", "campaign the ad group is in; required with --clear-bid or when the keyword has no bid of its own")
	_ = bid.MarkFlagRequired("ad-group-id")
	_ = bid.MarkFlagRequired("keyword-id")
	bingBiddingCmd.AddCommand(bid)

	addNegatives := bingWriteCmd("add", "Add negative keywords to a campaign or ad group", &bingAddNegativesArgs, runBingAddNegativeKeywords)
	addBingWriteFlags(addNegatives, &bingAddNegativesArgs.AccountID, &bingAddNegativesArgs.Confirm)
	addNegatives.Flags().StringVar(&bingAddNegativesArgs.CampaignID, "campaign-id", "", "campaign ID (this or --ad-group-id)")
	addNegatives.Flags().StringVar(&bingAddNegativesArgs.AdGroupID, "ad-group-id", "", "ad group ID (this or --campaign-id)")
	addNegatives.Flags().StringArrayVar(&bingAddNegativesArgs.Keywords, "keyword", nil, "negative keyword text (repeatable, required)")
	addNegatives.Flags().StringVar(&bingAddNegativesArgs.MatchType, "match-type", "PHRASE", "EXACT or PHRASE")
	_ = addNegatives.MarkFlagRequired("keyword")

	removeNegatives := bingWriteCmd("remove", "Remove negative keywords from a campaign or ad group", &bingRemoveNegativesArgs, runBingRemoveNegativeKeywords)
	addBingWriteFlags(removeNegatives, &bingRemoveNegativesArgs.AccountID, &bingRemoveNegativesArgs.Confirm)
	removeNegatives.Flags().StringVar(&bingRemoveNegativesArgs.CampaignID, "campaign-id", "", "campaign ID (required)")
	removeNegatives.Flags().StringVar(&bingRemoveNegativesArgs.AdGroupID, "ad-group-id", "", "remove from this ad group instead of the campaign")
	removeNegatives.Flags().StringSliceVar(&bingRemoveNegativesArgs.NegativeKeywordIDs, "negative-keyword-id", nil, "negative keyword ID (repeatable, required)")
	_ = removeNegatives.MarkFlagRequired("campaign-id")
	_ = removeNegatives.MarkFlagRequired("negative-keyword-id")
	bingNegativeKeywordsCmd.AddCommand(addNegatives, removeNegatives)
}
