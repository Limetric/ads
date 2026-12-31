package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
)

// Bing's half of the write path. Staging, the confirm token, its TTL, double
// confirmation, and the audit line are all shared (safety.go, write_tool.go);
// this file supplies only the endpoint a confirmed write goes to.

// Dispatch routes a confirmed Bing write to the correct operation. Microsoft
// has no single mutate endpoint — every entity type has its own — so unlike
// Google there is no meaningful default, and each write tool names its route.
const (
	dispatchBingUpdateCampaign  = "bing_update_campaign"
	dispatchBingUpdateAdGroups  = "bing_update_ad_groups"
	dispatchBingUpdateAds       = "bing_update_ads"
	dispatchBingUpdateKeywords  = "bing_update_keywords"
	dispatchBingAddKeywords     = "bing_add_keywords"
	dispatchBingDeleteKeywords  = "bing_delete_keywords"
	dispatchBingAddNegatives    = "bing_add_negative_keywords"
	dispatchBingDeleteNegatives = "bing_delete_negative_keywords"
	dispatchBingCreateCampaign  = "bing_create_campaign"
	dispatchBingCreateAdGroup   = "bing_create_ad_group"
	dispatchBingCreateAd        = "bing_create_ad"

	// Not a dispatch of its own: the second half of creating a campaign.
	bingAddCampaignCriterions = "bing_add_campaign_criterions"
)

// bingRoute is the operation a dispatch sends its staged request to.
type bingRoute struct {
	Method    string
	Operation string
	// Items is the request element holding the batch, which is what a partial
	// failure is counted against.
	Items string
}

// bingRoutes covers every write whose staged operation is one complete request
// body. Campaign updates have their own path (applyCampaignUpdate).
var bingRoutes = map[string]bingRoute{
	dispatchBingUpdateAdGroups:  {http.MethodPut, "AdGroups", "AdGroups"},
	dispatchBingUpdateAds:       {http.MethodPut, "Ads", "Ads"},
	dispatchBingUpdateKeywords:  {http.MethodPut, "Keywords", "Keywords"},
	dispatchBingAddKeywords:     {http.MethodPost, "Keywords", "Keywords"},
	dispatchBingDeleteKeywords:  {http.MethodDelete, "Keywords", "KeywordIds"},
	dispatchBingAddNegatives:    {http.MethodPost, "EntityNegativeKeywords", "EntityNegativeKeywords"},
	dispatchBingDeleteNegatives: {http.MethodDelete, "EntityNegativeKeywords", "EntityNegativeKeywords"},
	dispatchBingCreateCampaign:  {http.MethodPost, "Campaigns", "Campaigns"},
	dispatchBingCreateAdGroup:   {http.MethodPost, "AdGroups", "AdGroups"},
	dispatchBingCreateAd:        {http.MethodPost, "Ads", "Ads"},
	bingAddCampaignCriterions:   {http.MethodPost, "CampaignCriterions", "CampaignCriterions"},
}

// beginBingWrite is the start of every Bing write tool: refuse a blocked
// operation, then apply the write if the call carries a confirm token. done
// means the call is finished and res is its answer.
func beginBingWrite(ctx context.Context, c *BingClient, tool, confirm string) (res WriteResult, done bool, err error) {
	if err := checkBlockedOperation(tool, loadSafetyConfig()); err != nil {
		return WriteResult{}, true, toolError(tool, err)
	}
	if confirm == "" {
		return WriteResult{}, false, nil
	}
	res, err = applyConfirmed(ctx, c, tool, confirm)
	return res, true, err
}

// previewBingWrite stages a Bing write and returns its preview.
func previewBingWrite(w pendingWrite) (WriteResult, error) {
	w.Platform = bingPlatformName
	p, err := stageWrite(w)
	if err != nil {
		return WriteResult{}, err
	}
	return previewResult(p), nil
}

// platformName makes *BingClient a mutationApplier: Bing's namespace, which the
// confirm path checks a staged write against before applying it.
func (c *BingClient) platformName() string { return bingPlatformName }

// applyMutation makes *BingClient a mutationApplier: it executes a consumed
// pending write against the operation its Dispatch names.
//
// Partial success is checked on every route. Microsoft applies a batch
// item-by-item and returns entries only for the ones that failed, so a caller
// that ignores PartialErrors reports success for a write that did not happen.
func (c *BingClient) applyMutation(ctx context.Context, p *PendingMutation) (*applyOutcome, error) {
	switch p.Dispatch {
	case dispatchBingUpdateCampaign:
		return c.applyCampaignUpdate(ctx, p)
	case dispatchBingCreateCampaign:
		return c.applyCampaignCreate(ctx, p)
	}
	route, ok := bingRoutes[p.Dispatch]
	if !ok {
		return nil, fmt.Errorf("unknown Microsoft Advertising write route %q — the staged operation cannot be applied; re-run the original command for a fresh preview", p.Dispatch)
	}
	body, err := bingRequestBody(p.Operations, 0)
	if err != nil {
		return nil, err
	}
	created, err := c.applyRequest(ctx, route, p.CustomerID, body)
	if err != nil {
		return nil, err
	}
	return &applyOutcome{CreatedIDs: created}, nil
}

// bingRequestBody reads one staged request body back.
func bingRequestBody(ops []any, i int) (map[string]any, error) {
	if i < len(ops) {
		if body, ok := ops[i].(map[string]any); ok {
			return body, nil
		}
	}
	return nil, fmt.Errorf("confirmation is corrupt: it has no request to send — re-run the original command for a fresh preview")
}

// bingWriteResponse is the union of what the write operations return. An ID is
// null where the item at that position was not added.
type bingWriteResponse struct {
	CampaignIDs          []*string `json:"CampaignIds"`
	AdGroupIDs           []*string `json:"AdGroupIds"`
	AdIDs                []*string `json:"AdIds"`
	KeywordIDs           []*string `json:"KeywordIds"`
	CampaignCriterionIDs []*string `json:"CampaignCriterionIds"`
	NegativeKeywordIDs   []*struct {
		IDs []*string `json:"Ids"`
	} `json:"NegativeKeywordIds"`

	PartialErrors []bingErrorItem `json:"PartialErrors"`
	// NestedPartialErrors holds one entry per failed entity, each with the
	// errors of the items inside it.
	NestedPartialErrors []*struct {
		bingErrorItem
		BatchErrors []bingErrorItem `json:"BatchErrors"`
	} `json:"NestedPartialErrors"`
}

// createdIDs lists the IDs of everything that was added, and the positions in a
// batch of total items that got no ID.
func (r bingWriteResponse) createdIDs(total int) (ids []string, missing []int) {
	lists := [][]*string{r.CampaignIDs, r.AdGroupIDs, r.AdIDs, r.KeywordIDs, r.CampaignCriterionIDs}
	for _, entity := range r.NegativeKeywordIDs {
		if entity != nil {
			lists = append(lists, entity.IDs)
		}
	}
	all := slices.Concat(lists...)
	for i := range max(total, len(all)) {
		if i < len(all) && all[i] != nil {
			ids = append(ids, *all[i])
		} else {
			missing = append(missing, i)
		}
	}
	return ids, missing
}

// failure describes which of a request's total items failed, or returns nil
// when none did. nested says that the items are inside the request's single
// entity, as negative keywords are. missing lists the positions that got no ID;
// one that no error explains counts as failed too, because nothing confirms it.
func (r bingWriteResponse) failure(total int, nested bool, missing []int) error {
	errs := slices.Clone(r.PartialErrors)
	for _, entity := range r.NestedPartialErrors {
		if entity == nil {
			continue
		}
		switch {
		case nested && len(entity.BatchErrors) == 0:
			// The entity itself was refused, and every item with it.
			return fmt.Errorf("0 of %d item(s) applied; all failed: %s", total, entity.describe())
		case len(entity.BatchErrors) == 0:
			errs = append(errs, entity.bingErrorItem)
		default:
			for _, e := range entity.BatchErrors {
				if !nested {
					// The item is the entity; the inner index is a detail of it.
					e.Index = entity.Index
				}
				errs = append(errs, e)
			}
		}
	}
	explained, unplaced := map[int]bool{}, 0
	for _, e := range errs {
		if e.Index != nil {
			explained[*e.Index] = true
		} else {
			unplaced++
		}
	}
	for _, i := range missing {
		switch {
		case explained[i]:
		case unplaced > 0:
			unplaced-- // an error without a position accounts for this one
		default:
			errs = append(errs, bingErrorItem{Index: &i, Message: "the service returned neither an ID nor an error; check whether it exists before trying again"})
		}
	}
	return bingPartialErrors(errs, total)
}

// applyRequest sends one staged request and returns the IDs it created. When
// part of the batch failed, the error says which items did not land and names
// the IDs of those that did.
func (c *BingClient) applyRequest(ctx context.Context, route bingRoute, accountID string, body map[string]any) ([]string, error) {
	total, nested := bingBatchSize(body[route.Items])
	if total == 0 {
		return nil, fmt.Errorf("confirmation is corrupt: it has no %s — re-run the original command for a fresh preview", route.Items)
	}
	var response bingWriteResponse
	if err := c.call(ctx, bingCampaignService, route.Method, route.Operation, accountID, body, &response, retryWrites); err != nil {
		return nil, err
	}
	created, missing := response.createdIDs(total)
	if route.Method != http.MethodPost {
		missing = nil // only creating returns IDs
	}
	err := response.failure(total, nested, missing)
	if err != nil {
		if len(created) > 0 {
			err = fmt.Errorf("%w — created: %s", err, strings.Join(created, ", "))
		}
		return nil, err
	}
	return created, nil
}

// bingBatchSize counts the items in a request. Negative keywords are nested one
// level down, inside the single entity they belong to.
func bingBatchSize(items any) (total int, nested bool) {
	list, _ := items.([]any)
	if len(list) == 1 {
		if entity, ok := list[0].(map[string]any); ok {
			if negatives, ok := entity["NegativeKeywords"].([]any); ok {
				return len(negatives), true
			}
		}
	}
	return len(list), false
}

// applyCampaignCreate creates a campaign and then sets its locations, which
// Microsoft keeps outside the campaign and which need its ID.
func (c *BingClient) applyCampaignCreate(ctx context.Context, p *PendingMutation) (*applyOutcome, error) {
	body, err := bingRequestBody(p.Operations, 0)
	if err != nil {
		return nil, err
	}
	created, err := c.applyRequest(ctx, bingRoutes[dispatchBingCreateCampaign], p.CustomerID, body)
	if err != nil {
		return nil, err
	}
	if len(created) != 1 {
		return nil, fmt.Errorf("the service returned %d campaign IDs for one campaign (%s) — check `ads %s campaigns` before trying again", len(created), strings.Join(created, ", "), bingPlatformName)
	}
	for i := 1; i < len(p.Operations); i++ {
		targets, err := bingRequestBody(p.Operations, i)
		if err == nil {
			criterions, _ := targets["CampaignCriterions"].([]any)
			for _, criterion := range criterions {
				if criterion, ok := criterion.(map[string]any); ok {
					criterion["CampaignId"] = created[0]
				}
			}
			_, err = c.applyRequest(ctx, bingRoutes[bingAddCampaignCriterions], p.CustomerID, targets)
		}
		if err != nil {
			return nil, fmt.Errorf("campaign %s was created and is paused, but its locations are incomplete, so it could show ads worldwide. Set them in the Microsoft Advertising UI before you enable it, and do not create the campaign again: %w", created[0], err)
		}
	}
	return &applyOutcome{CreatedIDs: created}, nil
}

// applyCampaignUpdate applies a staged UpdateCampaigns call.
func (c *BingClient) applyCampaignUpdate(ctx context.Context, p *PendingMutation) (*applyOutcome, error) {
	campaigns, err := bingCampaignOperations(p.Operations)
	if err != nil {
		return nil, err
	}
	response, err := c.UpdateCampaigns(ctx, p.CustomerID, campaigns)
	if err != nil {
		return nil, err
	}
	if err := bingPartialErrors(response.PartialErrors, len(campaigns)); err != nil {
		return nil, err
	}
	results := make([]json.RawMessage, 0, len(campaigns))
	for _, campaign := range campaigns {
		encoded, err := json.Marshal(campaign)
		if err != nil {
			return nil, err
		}
		results = append(results, encoded)
	}
	return &applyOutcome{Results: results}, nil
}

// bingCampaignOperations reads the staged campaign payloads back.
//
// A pending file is JSON that has been to disk and back, so the operations
// arrive as map[string]any regardless of what staged them. Anything else means
// the file was tampered with or written by a different version, and applying a
// half-understood payload to a live account is not the way to find out which.
func bingCampaignOperations(ops []any) ([]any, error) {
	if len(ops) == 0 {
		return nil, fmt.Errorf("campaign update confirmation has no operations")
	}
	campaigns := make([]any, 0, len(ops))
	for i, op := range ops {
		m, ok := op.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("campaign update confirmation is corrupt: operation %d is not an object", i)
		}
		if _, ok := m["Id"]; !ok {
			return nil, fmt.Errorf("campaign update confirmation is corrupt: operation %d has no campaign Id", i)
		}
		campaigns = append(campaigns, m)
	}
	return campaigns, nil
}
