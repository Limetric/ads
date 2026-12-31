package main

import (
	"context"
	"fmt"
	"strings"

	"github.com/spf13/cobra"
)

// Microsoft's names for the two statuses a caller can set.
const (
	bingStatusActive = "Active"
	bingStatusPaused = "Paused"
)

// BingEntityActionArgs pauses or enables a single entity.
type BingEntityActionArgs struct {
	AccountID  string `json:"account_id,omitempty" jsonschema:"the Microsoft Advertising account that owns the entity; omit to use the configured default account"`
	EntityType string `json:"entity_type" jsonschema:"one of: campaign, ad_group, ad, keyword"`
	EntityID   string `json:"entity_id" jsonschema:"the entity ID: a campaign ID, campaignId~adGroupId for an ad group, or adGroupId~entityId for an ad or keyword (e.g. 111~222)"`
	Confirm    string `json:"confirm,omitempty" jsonschema:"a confirm token from a previous preview; omit to preview"`
}

func runBingPauseEntity(ctx context.Context, c *BingClient, args BingEntityActionArgs) (WriteResult, error) {
	return bingStatusChange(ctx, c, args, "pause_entity", bingStatusPaused)
}

func runBingEnableEntity(ctx context.Context, c *BingClient, args BingEntityActionArgs) (WriteResult, error) {
	return bingStatusChange(ctx, c, args, "enable_entity", bingStatusActive)
}

// bingStatusTarget is the entity a status change acts on.
type bingStatusTarget struct {
	Label    string // how the preview names it
	Status   string // its status now
	Dispatch string
	// Operation is the staged update, in the form its dispatch expects.
	Operation map[string]any
}

// bingStatusChange stages or applies a status update. The entity is read first,
// so that a wrong ID fails now and the preview can name what will change.
func bingStatusChange(ctx context.Context, c *BingClient, args BingEntityActionArgs, tool, status string) (WriteResult, error) {
	if res, done, err := beginBingWrite(ctx, c, tool, args.Confirm); done {
		return res, err
	}
	accountID, err := c.resolveAccountID(args.AccountID)
	if err != nil {
		return WriteResult{}, err
	}
	target, err := findBingStatusTarget(ctx, c, accountID, args.EntityType, args.EntityID, status)
	if err != nil {
		return WriteResult{}, toolError(tool, err)
	}
	return previewBingWrite(pendingWrite{
		Tool:       tool,
		CustomerID: accountID,
		Summary:    fmt.Sprintf("Set %s to %s (now %s)", target.Label, status, target.Status),
		Dispatch:   target.Dispatch,
		Operations: []any{target.Operation},
	})
}

// findBingStatusTarget looks up an entity and builds the update for it.
func findBingStatusTarget(ctx context.Context, c *BingClient, accountID, entityType, entityID, status string) (*bingStatusTarget, error) {
	if entityType == "campaign" {
		id, err := bingEntityID("entity_id", entityID)
		if err != nil {
			return nil, err
		}
		campaign, err := c.GetCampaign(ctx, accountID, id)
		if err != nil {
			return nil, err
		}
		if campaign == nil {
			return nil, fmt.Errorf("campaign %s was not found in account %s", id, accountID)
		}
		return &bingStatusTarget{
			Label:     fmt.Sprintf("campaign %q (%s)", campaign.Name, id),
			Status:    campaign.Status,
			Dispatch:  dispatchBingUpdateCampaign,
			Operation: map[string]any{"Id": id, "Status": status},
		}, nil
	}

	parents := map[string]string{"ad_group": "campaignId", "ad": "adGroupId", "keyword": "adGroupId"}
	parentName, ok := parents[entityType]
	if !ok {
		return nil, fmt.Errorf("invalid entity type %q: must be one of: campaign, ad_group, ad, keyword", entityType)
	}
	parent, child, found := strings.Cut(entityID, "~")
	if !found || !validBingID(parent) || !validBingID(child) {
		return nil, fmt.Errorf("entity_id for %s must be %s~id with numeric parts (e.g. 111~222), got %q", entityType, parentName, entityID)
	}

	update := map[string]any{"Id": child, "Status": status}
	switch entityType {
	case "ad_group":
		adGroups, err := c.ListAdGroups(ctx, accountID, parent)
		if err != nil {
			return nil, err
		}
		for _, adGroup := range adGroups {
			if adGroup.ID == child {
				return &bingStatusTarget{
					Label:     fmt.Sprintf("ad group %q (%s)", adGroup.Name, child),
					Status:    adGroup.Status,
					Dispatch:  dispatchBingUpdateAdGroups,
					Operation: map[string]any{"CampaignId": parent, "AdGroups": []any{update}},
				}, nil
			}
		}
		return nil, fmt.Errorf("ad group %s was not found in campaign %s", child, parent)
	case "ad":
		ads, err := c.ListAds(ctx, accountID, parent)
		if err != nil {
			return nil, err
		}
		for _, ad := range ads {
			if ad.ID == child {
				// Ads are polymorphic: the service needs the type to know what
				// kind of ad it is reading.
				update["Type"] = ad.Type
				return &bingStatusTarget{
					Label:     fmt.Sprintf("%s ad %s", ad.Type, child),
					Status:    ad.Status,
					Dispatch:  dispatchBingUpdateAds,
					Operation: map[string]any{"AdGroupId": parent, "Ads": []any{update}},
				}, nil
			}
		}
		return nil, fmt.Errorf("ad %s was not found in ad group %s", child, parent)
	default: // keyword
		keyword, err := c.getKeyword(ctx, accountID, parent, child)
		if err != nil {
			return nil, err
		}
		return &bingStatusTarget{
			Label:     fmt.Sprintf("keyword %q (%s, %s)", keyword.Text, keyword.MatchType, child),
			Status:    keyword.Status,
			Dispatch:  dispatchBingUpdateKeywords,
			Operation: map[string]any{"AdGroupId": parent, "Keywords": []any{update}},
		}, nil
	}
}

// getKeyword returns one keyword, or an error when the ad group has none with
// that ID.
func (c *BingClient) getKeyword(ctx context.Context, accountID, adGroupID, keywordID string) (*BingKeyword, error) {
	keywords, err := c.ListKeywords(ctx, accountID, adGroupID)
	if err != nil {
		return nil, err
	}
	for i := range keywords {
		if keywords[i].ID == keywordID {
			return &keywords[i], nil
		}
	}
	return nil, fmt.Errorf("keyword %s was not found in ad group %s", keywordID, adGroupID)
}

// bingEnableHint tells an agent how to start something that was created paused.
func bingEnableHint(entityType, entityID string) *NextActionHint {
	return &NextActionHint{
		Tool:        bingPlatformName + "_enable_entity",
		Params:      map[string]any{"entity_type": entityType, "entity_id": entityID},
		Description: fmt.Sprintf("Created paused. Once applied, take the new ID from created_ids and call %s_enable_entity with entity_type=%q and entity_id=%q to start it.", bingPlatformName, entityType, entityID),
	}
}

// --- CLI front-end ---

// bingWriteCmd builds the command for one write tool.
func bingWriteCmd[A any](use, short string, args *A, run func(context.Context, *BingClient, A) (WriteResult, error)) *cobra.Command {
	return &cobra.Command{
		Use:   use,
		Short: short + " (previews first; --confirm to apply)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			client, err := newBingClient(cmd.Context())
			if err != nil {
				return err
			}
			res, err := run(cmd.Context(), client, *args)
			if err != nil {
				return err
			}
			return printJSON(cmd.OutOrStdout(), res)
		},
	}
}

// addBingWriteFlags registers the flags every write command has.
func addBingWriteFlags(cmd *cobra.Command, accountID, confirm *string) {
	addBingAccountFlag(cmd, accountID)
	cmd.Flags().StringVar(confirm, "confirm", "", "confirm token from a previous preview")
}

var (
	bingPauseArgs  BingEntityActionArgs
	bingEnableArgs BingEntityActionArgs

	bingPauseCmd  = bingWriteCmd("pause", "Pause a campaign, ad group, ad, or keyword", &bingPauseArgs, runBingPauseEntity)
	bingEnableCmd = bingWriteCmd("enable", "Enable a campaign, ad group, ad, or keyword", &bingEnableArgs, runBingEnableEntity)
)

func init() {
	for cmd, args := range map[*cobra.Command]*BingEntityActionArgs{bingPauseCmd: &bingPauseArgs, bingEnableCmd: &bingEnableArgs} {
		addBingWriteFlags(cmd, &args.AccountID, &args.Confirm)
		cmd.Flags().StringVar(&args.EntityType, "type", "", "entity type: campaign, ad_group, ad, or keyword (required)")
		cmd.Flags().StringVar(&args.EntityID, "id", "", "entity ID; campaignId~adGroupId for an ad group, adGroupId~id for an ad or keyword (required)")
		_ = cmd.MarkFlagRequired("type")
		_ = cmd.MarkFlagRequired("id")
	}
}
