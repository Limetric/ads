package main

import (
	"context"
	"fmt"

	"github.com/spf13/cobra"
)

// The two entity types that can hold negative keywords.
const (
	bingEntityCampaign = "Campaign"
	bingEntityAdGroup  = "AdGroup"
)

// BingNegativeKeyword is a negative keyword as the REST API returns it.
type BingNegativeKeyword struct {
	ID        string `json:"Id"`
	Text      string `json:"Text"`
	MatchType string `json:"MatchType"`
}

// ListNegativeKeywords returns the negatives set directly on a campaign, or on
// one of its ad groups when adGroupID is given.
func (c *BingClient) ListNegativeKeywords(ctx context.Context, accountID, campaignID, adGroupID string) ([]BingNegativeKeyword, error) {
	body := map[string]any{"EntityType": bingEntityCampaign, "EntityIds": []string{campaignID}}
	if adGroupID != "" {
		body = map[string]any{
			"EntityType":     bingEntityAdGroup,
			"EntityIds":      []string{adGroupID},
			"ParentEntityId": campaignID,
		}
	}
	var out struct {
		// An entity that could not be read comes back as null here and as an
		// entry in PartialErrors.
		EntityNegativeKeywords []*struct {
			NegativeKeywords []BingNegativeKeyword `json:"NegativeKeywords"`
		} `json:"EntityNegativeKeywords"`
		PartialErrors []bingErrorItem `json:"PartialErrors"`
	}
	if err := c.post(ctx, bingCampaignService, "NegativeKeywords/QueryByEntityIds", accountID, body, &out); err != nil {
		return nil, err
	}
	if len(out.PartialErrors) > 0 {
		return nil, fmt.Errorf("read negative keywords: %s", out.PartialErrors[0].describe())
	}
	var negatives []BingNegativeKeyword
	for _, entity := range out.EntityNegativeKeywords {
		if entity != nil {
			negatives = append(negatives, entity.NegativeKeywords...)
		}
	}
	return negatives, nil
}

// BingNegativeKeywordsArgs lists the negatives on a campaign or ad group.
type BingNegativeKeywordsArgs struct {
	AccountID  string `json:"account_id,omitempty" jsonschema:"the Microsoft Advertising account ID; omit to use the configured default account"`
	CampaignID string `json:"campaign_id" jsonschema:"the campaign whose negative keywords to list, or the campaign the ad group belongs to"`
	AdGroupID  string `json:"ad_group_id,omitempty" jsonschema:"list this ad group's negative keywords instead of the campaign's"`
}

// BingNegativeKeywordRow is one negative keyword, flattened for output.
type BingNegativeKeywordRow struct {
	NegativeKeywordID string `json:"negative_keyword_id"`
	Text              string `json:"text"`
	MatchType         string `json:"match_type,omitempty"`
}

// BingNegativeKeywordsResult is the structured output of bing_negative_keywords.
type BingNegativeKeywordsResult struct {
	// Level says which entity the negatives sit on: Campaign or AdGroup.
	Level            string                   `json:"level"`
	NegativeKeywords []BingNegativeKeywordRow `json:"negative_keywords"`
	TotalCount       int                      `json:"total_count"`
	Message          string                   `json:"message,omitempty"`
}

// runBingNegativeKeywords lists the negatives on one campaign or ad group.
func runBingNegativeKeywords(ctx context.Context, c *BingClient, args BingNegativeKeywordsArgs) (BingNegativeKeywordsResult, error) {
	accountID, err := c.resolveAccountID(args.AccountID)
	if err != nil {
		return BingNegativeKeywordsResult{}, err
	}
	campaignID, err := bingEntityID("campaign_id", args.CampaignID)
	if err != nil {
		return BingNegativeKeywordsResult{}, err
	}
	level, adGroupID := bingEntityCampaign, ""
	message := "Negatives set on the campaign itself. Its ad groups can have their own (pass ad_group_id), and negatives from shared lists are not included."
	if args.AdGroupID != "" {
		level = bingEntityAdGroup
		message = "Negatives set on the ad group itself. The campaign's negatives also apply (omit ad_group_id to list them), and negatives from shared lists are not included."
		if adGroupID, err = bingEntityID("ad_group_id", args.AdGroupID); err != nil {
			return BingNegativeKeywordsResult{}, err
		}
	}
	negatives, err := c.ListNegativeKeywords(ctx, accountID, campaignID, adGroupID)
	if err != nil {
		return BingNegativeKeywordsResult{}, toolError("negative_keywords", err)
	}
	rows := make([]BingNegativeKeywordRow, 0, len(negatives))
	for _, negative := range negatives {
		rows = append(rows, BingNegativeKeywordRow{
			NegativeKeywordID: negative.ID,
			Text:              negative.Text,
			MatchType:         negative.MatchType,
		})
	}
	return BingNegativeKeywordsResult{Level: level, NegativeKeywords: rows, TotalCount: len(rows), Message: message}, nil
}

// --- CLI front-end ---

var bingNegativeKeywordsArgs BingNegativeKeywordsArgs

var bingNegativeKeywordsCmd = &cobra.Command{
	Use:   "negative-keywords",
	Short: "List the negative keywords on a campaign or ad group",
	Args:  cobra.NoArgs,
	RunE: func(cmd *cobra.Command, _ []string) error {
		client, err := newBingClient(cmd.Context())
		if err != nil {
			return err
		}
		res, err := runBingNegativeKeywords(cmd.Context(), client, bingNegativeKeywordsArgs)
		if err != nil {
			return err
		}
		return printJSON(cmd.OutOrStdout(), res)
	},
}

func init() {
	addBingAccountFlag(bingNegativeKeywordsCmd, &bingNegativeKeywordsArgs.AccountID)
	bingNegativeKeywordsCmd.Flags().StringVar(&bingNegativeKeywordsArgs.CampaignID, "campaign-id", "", "campaign ID (required)")
	bingNegativeKeywordsCmd.Flags().StringVar(&bingNegativeKeywordsArgs.AdGroupID, "ad-group-id", "", "list this ad group's negatives instead of the campaign's")
	_ = bingNegativeKeywordsCmd.MarkFlagRequired("campaign-id")
}
