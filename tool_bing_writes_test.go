package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// bingWrite is one recorded write request.
type bingWrite struct {
	Call string // "METHOD /path under the service"
	Body map[string]any
}

// bingWriteServer answers reads with a small account and records every write.
// responses maps "METHOD Operation" to the write's JSON answer; {} otherwise.
func bingWriteServer(t *testing.T, responses map[string]string) (*BingClient, *[]bingWrite) {
	t.Helper()
	useTempState(t)
	reads := map[string]string{
		"Campaigns/QueryByAccountId":            `{"Campaigns":[{"Id":"1","Name":"Brand","Status":"Active","Languages":["English"]},{"Id":"5","Name":"Bare","Status":"Paused"}]}`,
		"AdGroups/QueryByCampaignId":            `{"AdGroups":[{"Id":"11","Name":"Core","Status":"Active","CpcBid":{"Amount":0.5}},{"Id":"12","Name":"No bid","Status":"Active"}]}`,
		"Ads/QueryByAdGroupId":                  `{"Ads":[{"Id":"31","Type":"ResponsiveSearch","Status":"Paused"}]}`,
		"Keywords/QueryByAdGroupId":             `{"Keywords":[{"Id":"21","Text":"shoes","MatchType":"Exact","Status":"Active","Bid":{"Amount":1.0}},{"Id":"22","Text":"boots","MatchType":"Broad","Status":"Paused","Bid":null}]}`,
		"NegativeKeywords/QueryByEntityIds":     `{"EntityNegativeKeywords":[{"NegativeKeywords":[{"Id":"9","Text":"free","MatchType":"Phrase"}]}]}`,
		"/CustomerManagement/v13/Account/Query": `{"Account":{"Id":"123456","TimeZone":"PacificTimeUSCanadaTijuana"}}`,
	}
	var writes []bingWrite
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		operation := strings.TrimPrefix(r.URL.Path, "/CampaignManagement/v13/")
		if body, ok := reads[operation]; ok {
			_, _ = w.Write([]byte(body))
			return
		}
		call := r.Method + " " + operation
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("%s: %v", call, err)
		}
		writes = append(writes, bingWrite{call, body})
		response := responses[call]
		if response == "" {
			response = `{"PartialErrors":[]}`
		}
		_, _ = w.Write([]byte(response))
	}))
	t.Cleanup(srv.Close)
	return newTestBingClient(t, srv), &writes
}

// confirmBing applies a preview the way `ads confirm` does, both times when the
// write needs two confirmations.
func confirmBing(ctx context.Context, c *BingClient, preview WriteResult) (WriteResult, error) {
	for {
		res, err := runConfirm(ctx, c, preview.Token)
		if err != nil || res.Applied {
			return res.WriteResult, err
		}
		preview = res.WriteResult
	}
}

func TestBingWrites_PreviewThenApply(t *testing.T) {
	headlines := []string{"One", "Two", "Three"}
	descriptions := []string{"First.", "Second."}
	for name, tc := range map[string]struct {
		run      func(context.Context, *BingClient) (WriteResult, error)
		response string
		preview  []string
		call     string
		body     string
		created  string
		double   bool
	}{
		"pause campaign": {
			run: func(ctx context.Context, c *BingClient) (WriteResult, error) {
				return runBingPauseEntity(ctx, c, BingEntityActionArgs{EntityType: "campaign", EntityID: "1"})
			},
			preview: []string{`campaign "Brand" (1) to Paused (now Active)`},
			call:    "PUT Campaigns",
			body:    `{"AccountId":"123456","Campaigns":[{"Id":"1","Status":"Paused"}]}`,
		},
		"pause ad group": {
			run: func(ctx context.Context, c *BingClient) (WriteResult, error) {
				return runBingPauseEntity(ctx, c, BingEntityActionArgs{EntityType: "ad_group", EntityID: "1~11"})
			},
			preview: []string{`ad group "Core" (11) to Paused`},
			call:    "PUT AdGroups",
			body:    `{"CampaignId":"1","AdGroups":[{"Id":"11","Status":"Paused"}]}`,
		},
		"enable ad": {
			run: func(ctx context.Context, c *BingClient) (WriteResult, error) {
				return runBingEnableEntity(ctx, c, BingEntityActionArgs{EntityType: "ad", EntityID: "11~31"})
			},
			preview: []string{"ResponsiveSearch ad 31 to Active (now Paused)"},
			call:    "PUT Ads",
			body:    `{"AdGroupId":"11","Ads":[{"Id":"31","Type":"ResponsiveSearch","Status":"Active"}]}`,
		},
		"enable keyword": {
			run: func(ctx context.Context, c *BingClient) (WriteResult, error) {
				return runBingEnableEntity(ctx, c, BingEntityActionArgs{EntityType: "keyword", EntityID: "11~22"})
			},
			preview: []string{`keyword "boots" (Broad, 22) to Active`},
			call:    "PUT Keywords",
			body:    `{"AdGroupId":"11","Keywords":[{"Id":"22","Status":"Active"}]}`,
		},
		"add keywords": {
			run: func(ctx context.Context, c *BingClient) (WriteResult, error) {
				return runBingDraftKeywords(ctx, c, BingDraftKeywordsArgs{AdGroupID: "11", Keywords: []KeywordWithMatchType{{" red shoes ", "EXACT"}, {"trainers", "broad"}}})
			},
			response: `{"KeywordIds":["41","42"],"PartialErrors":[]}`,
			preview:  []string{"Add 2 keyword(s)", "start active", "red shoes (Exact)", "trainers (Broad)"},
			call:     "POST Keywords",
			body:     `{"AdGroupId":"11","Keywords":[{"Text":"red shoes","MatchType":"Exact"},{"Text":"trainers","MatchType":"Broad"}]}`,
			created:  "41,42",
		},
		"remove keywords": {
			run: func(ctx context.Context, c *BingClient) (WriteResult, error) {
				return runBingRemoveKeywords(ctx, c, BingRemoveKeywordsArgs{AdGroupID: "11", KeywordIDs: []string{"21", "22", "21"}})
			},
			preview: []string{"REMOVE 2 keyword(s)", "21: shoes (Exact)", "22: boots (Broad)"},
			call:    "DELETE Keywords",
			body:    `{"AdGroupId":"11","KeywordIds":["21","22"]}`,
			double:  true,
		},
		"set bid": {
			run: func(ctx context.Context, c *BingClient) (WriteResult, error) {
				return runBingUpdateKeywordBid(ctx, c, BingUpdateKeywordBidArgs{AdGroupID: "11", KeywordID: "21", NewBid: 1.5})
			},
			preview: []string{`"shoes" (21) to 1.50, now 1.00`},
			call:    "PUT Keywords",
			body:    `{"AdGroupId":"11","Keywords":[{"Id":"21","Bid":{"Amount":1.5}}]}`,
		},
		"set bid over the inherited one": {
			run: func(ctx context.Context, c *BingClient) (WriteResult, error) {
				return runBingUpdateKeywordBid(ctx, c, BingUpdateKeywordBidArgs{CampaignID: "1", AdGroupID: "11", KeywordID: "22", NewBid: 0.9})
			},
			preview: []string{"to 0.90, now the ad group's default of 0.50"},
			call:    "PUT Keywords",
			body:    `{"AdGroupId":"11","Keywords":[{"Id":"22","Bid":{"Amount":0.9}}]}`,
		},
		"clear bid": {
			run: func(ctx context.Context, c *BingClient) (WriteResult, error) {
				return runBingUpdateKeywordBid(ctx, c, BingUpdateKeywordBidArgs{CampaignID: "1", AdGroupID: "11", KeywordID: "21", ClearBid: true})
			},
			preview: []string{"Clear the bid", "now 1.00", "default of 0.50 applies"},
			call:    "PUT Keywords",
			body:    `{"AdGroupId":"11","Keywords":[{"Id":"21","Bid":{"Amount":null}}]}`,
		},
		"add campaign negatives": {
			run: func(ctx context.Context, c *BingClient) (WriteResult, error) {
				return runBingAddNegativeKeywords(ctx, c, BingAddNegativeKeywordsArgs{CampaignID: "1", Keywords: []string{"free", "cheap"}, MatchType: "PHRASE"})
			},
			response: `{"NegativeKeywordIds":[{"Ids":["51","52"]}],"NestedPartialErrors":[]}`,
			preview:  []string{"2 phrase negative keyword(s) to campaign 1", "cheap"},
			call:     "POST EntityNegativeKeywords",
			body:     `{"EntityNegativeKeywords":[{"EntityId":"1","EntityType":"Campaign","NegativeKeywords":[{"Text":"free","MatchType":"Phrase"},{"Text":"cheap","MatchType":"Phrase"}]}]}`,
			created:  "51,52",
		},
		"remove ad group negatives": {
			run: func(ctx context.Context, c *BingClient) (WriteResult, error) {
				return runBingRemoveNegativeKeywords(ctx, c, BingRemoveNegativeKeywordsArgs{CampaignID: "1", AdGroupID: "11", NegativeKeywordIDs: []string{"9"}})
			},
			preview: []string{"from ad group 11", "9: free (Phrase)"},
			call:    "DELETE EntityNegativeKeywords",
			body:    `{"EntityNegativeKeywords":[{"EntityId":"11","EntityType":"AdGroup","NegativeKeywords":[{"Id":"9"}]}]}`,
			double:  true,
		},
		"create ad group": {
			run: func(ctx context.Context, c *BingClient) (WriteResult, error) {
				return runBingCreateAdGroup(ctx, c, BingCreateAdGroupArgs{CampaignID: "1", Name: "New", CpcBid: 0.8})
			},
			response: `{"AdGroupIds":["61"]}`,
			preview:  []string{`paused ad group "New" in campaign "Brand"`, "0.80"},
			call:     "POST AdGroups",
			body:     `{"CampaignId":"1","AdGroups":[{"Name":"New","Status":"Paused","CpcBid":{"Amount":0.8}}]}`,
			created:  "61",
		},
		"create ad": {
			run: func(ctx context.Context, c *BingClient) (WriteResult, error) {
				return runBingDraftResponsiveSearchAd(ctx, c, BingDraftRsaArgs{AdGroupID: "11", Headlines: headlines, Descriptions: descriptions, FinalURL: "https://example.com", Path1: "sale", Path2: "shoes"})
			},
			response: `{"AdIds":["71"]}`,
			preview:  []string{"paused responsive search ad", "One | Two | Three", "https://example.com", "sale/shoes"},
			call:     "POST Ads",
			body: `{"AdGroupId":"11","Ads":[{"Type":"ResponsiveSearch","Status":"Paused","FinalUrls":["https://example.com"],"Path1":"sale","Path2":"shoes",
				"Headlines":[{"Asset":{"Type":"TextAsset","Text":"One"}},{"Asset":{"Type":"TextAsset","Text":"Two"}},{"Asset":{"Type":"TextAsset","Text":"Three"}}],
				"Descriptions":[{"Asset":{"Type":"TextAsset","Text":"First."}},{"Asset":{"Type":"TextAsset","Text":"Second."}}]}]}`,
			created: "71",
		},
	} {
		t.Run(name, func(t *testing.T) {
			c, writes := bingWriteServer(t, map[string]string{tc.call: tc.response})
			preview, err := tc.run(t.Context(), c)
			if err != nil {
				t.Fatalf("preview: %v", err)
			}
			if len(*writes) != 0 || preview.Applied || preview.Token == "" {
				t.Fatalf("the first call must only preview: %+v, writes %+v", preview, *writes)
			}
			for _, want := range tc.preview {
				if !strings.Contains(preview.Preview, want) {
					t.Errorf("preview is missing %q:\n%s", want, preview.Preview)
				}
			}
			if tc.double {
				first, err := runConfirm(t.Context(), c, preview.Token)
				if err != nil || first.Applied || len(*writes) != 0 {
					t.Fatalf("a removal needs two confirmations: %+v, %v", first, err)
				}
				preview = first.WriteResult
			}
			applied, err := confirmBing(t.Context(), c, preview)
			if err != nil {
				t.Fatalf("apply: %v", err)
			}
			if len(*writes) != 1 || (*writes)[0].Call != tc.call {
				t.Fatalf("writes = %+v, want one %s", *writes, tc.call)
			}
			assertBingBody(t, (*writes)[0].Body, tc.body)
			if got := strings.Join(applied.CreatedIDs, ","); got != tc.created {
				t.Errorf("created IDs = %q, want %q", got, tc.created)
			}
		})
	}
}

func TestBingDraftCampaign(t *testing.T) {
	args := BingDraftCampaignArgs{
		Name: "Shoes", DailyBudget: 25, Languages: []string{"English"}, LocationIDs: []string{"190"},
		BiddingStrategy: "MAXIMIZE_CONVERSIONS", TargetCPA: 12.5,
	}
	const campaignBody = `{"AccountId":"123456","Campaigns":[{"Name":"Shoes","CampaignType":"Search","Status":"Paused",
		"BudgetType":"DailyBudgetStandard","DailyBudget":25,"TimeZone":"PacificTimeUSCanadaTijuana","Languages":["English"],
		"BiddingScheme":{"Type":"MaxConversions","TargetCpa":12.5}}]}`
	const locationBody = `{"CriterionType":"Targets","CampaignCriterions":[{"Type":"BiddableCampaignCriterion","CampaignId":"81",
		"Criterion":{"Type":"LocationCriterion","LocationId":"190"},"CriterionBid":{"Type":"BidMultiplier","Multiplier":0}}]}`

	t.Run("with locations", func(t *testing.T) {
		c, writes := bingWriteServer(t, map[string]string{"POST Campaigns": `{"CampaignIds":["81"]}`, "POST CampaignCriterions": `{"CampaignCriterionIds":["7"],"NestedPartialErrors":[]}`})
		preview, err := runBingDraftCampaign(t.Context(), c, args)
		if err != nil {
			t.Fatal(err)
		}
		if preview.StatusAfterApply != "Paused" || preview.NextActionHint == nil || preview.NextActionHint.Tool != "bing_enable_entity" {
			t.Errorf("preview = %+v", preview)
		}
		applied, err := confirmBing(t.Context(), c, preview)
		if err != nil {
			t.Fatal(err)
		}
		if len(*writes) != 2 || (*writes)[1].Call != "POST CampaignCriterions" {
			t.Fatalf("writes = %+v", *writes)
		}
		assertBingBody(t, (*writes)[0].Body, campaignBody)
		assertBingBody(t, (*writes)[1].Body, locationBody)
		if strings.Join(applied.CreatedIDs, ",") != "81" {
			t.Errorf("created IDs = %v", applied.CreatedIDs)
		}
	})

	t.Run("locations rejected", func(t *testing.T) {
		c, _ := bingWriteServer(t, map[string]string{
			"POST Campaigns":          `{"CampaignIds":["81"]}`,
			"POST CampaignCriterions": `{"CampaignCriterionIds":[null],"NestedPartialErrors":[{"Code":1,"ErrorCode":"InvalidLocationId","Index":0,"BatchErrors":null}]}`,
		})
		preview, err := runBingDraftCampaign(t.Context(), c, args)
		if err != nil {
			t.Fatal(err)
		}
		// The campaign exists by now, so the error has to say so.
		_, err = confirmBing(t.Context(), c, preview)
		if err == nil || !strings.Contains(err.Error(), "campaign 81 was created") || !strings.Contains(err.Error(), "InvalidLocationId") {
			t.Errorf("error = %v", err)
		}
	})

	t.Run("ambiguous campaign ID", func(t *testing.T) {
		c, writes := bingWriteServer(t, map[string]string{"POST Campaigns": `{"CampaignIds":["81","82"]}`})
		preview, err := runBingDraftCampaign(t.Context(), c, args)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := confirmBing(t.Context(), c, preview); err == nil || !strings.Contains(err.Error(), "81, 82") || len(*writes) != 1 {
			t.Errorf("no locations may be set on an ambiguous campaign: %v, writes %+v", err, *writes)
		}
	})

	t.Run("no locations", func(t *testing.T) {
		c, writes := bingWriteServer(t, map[string]string{"POST Campaigns": `{"CampaignIds":["81"]}`})
		worldwide := args
		worldwide.LocationIDs = nil
		preview, err := runBingDraftCampaign(t.Context(), c, worldwide)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(preview.Preview, "WHOLE WORLD") {
			t.Errorf("preview must warn about worldwide targeting:\n%s", preview.Preview)
		}
		if _, err := confirmBing(t.Context(), c, preview); err != nil || len(*writes) != 1 {
			t.Errorf("writes = %+v, err %v", *writes, err)
		}
	})

	t.Run("cap lowered before confirm", func(t *testing.T) {
		c, writes := bingWriteServer(t, nil)
		preview, err := runBingDraftCampaign(t.Context(), c, args)
		if err != nil {
			t.Fatal(err)
		}
		t.Setenv("ADS_MAX_DAILY_BUDGET", "10")
		if _, err := confirmBing(t.Context(), c, preview); err == nil || len(*writes) != 0 {
			t.Errorf("a lowered cap must stop the write: %v", err)
		}
	})
}

func TestBingWrites_PartialFailureNamesWhatLanded(t *testing.T) {
	run := func(t *testing.T, call, response string, preview func(*BingClient) (WriteResult, error)) error {
		c, _ := bingWriteServer(t, map[string]string{call: response})
		p, err := preview(c)
		if err != nil {
			t.Fatal(err)
		}
		_, err = confirmBing(t.Context(), c, p)
		return err
	}
	// Two errors on one item is still one failed item.
	err := run(t, "POST Keywords", `{"KeywordIds":["41",null],"PartialErrors":[
		{"ErrorCode":"KeywordTooLong","Code":1,"Index":1},{"ErrorCode":"EditorialRejected","Code":2,"Index":1}]}`,
		func(c *BingClient) (WriteResult, error) {
			return runBingDraftKeywords(t.Context(), c, BingDraftKeywordsArgs{AdGroupID: "11", Keywords: []KeywordWithMatchType{{"a", "EXACT"}, {"b", "EXACT"}}})
		})
	if err == nil || !strings.Contains(err.Error(), "1 of 2 item(s) applied; 1 failed") || !strings.Contains(err.Error(), "created: 41") {
		t.Errorf("error = %v", err)
	}
	err = run(t, "POST EntityNegativeKeywords", `{"NegativeKeywordIds":[{"Ids":["51",null]}],"NestedPartialErrors":[null,{"BatchErrors":[{"ErrorCode":"DuplicateNegative","Code":3,"Index":1}]}]}`,
		func(c *BingClient) (WriteResult, error) {
			return runBingAddNegativeKeywords(t.Context(), c, BingAddNegativeKeywordsArgs{AdGroupID: "11", Keywords: []string{"a", "b"}, MatchType: "EXACT"})
		})
	if err == nil || !strings.Contains(err.Error(), "1 of 2 item(s) applied") || !strings.Contains(err.Error(), "DuplicateNegative") || !strings.Contains(err.Error(), "created: 51") {
		t.Errorf("error = %v", err)
	}
	// The campaign or ad group itself was refused, so none of its negatives landed.
	err = run(t, "POST EntityNegativeKeywords", `{"NegativeKeywordIds":[null],"NestedPartialErrors":[{"ErrorCode":"InvalidEntityId","Code":4,"Index":0,"BatchErrors":[]}]}`,
		func(c *BingClient) (WriteResult, error) {
			return runBingAddNegativeKeywords(t.Context(), c, BingAddNegativeKeywordsArgs{AdGroupID: "11", Keywords: []string{"a", "b"}, MatchType: "EXACT"})
		})
	if err == nil || !strings.Contains(err.Error(), "0 of 2 item(s) applied") || !strings.Contains(err.Error(), "InvalidEntityId") {
		t.Errorf("error = %v", err)
	}
	// A missing ID without an error is not success either.
	err = run(t, "POST Keywords", `{"KeywordIds":["41",null],"PartialErrors":[]}`,
		func(c *BingClient) (WriteResult, error) {
			return runBingDraftKeywords(t.Context(), c, BingDraftKeywordsArgs{AdGroupID: "11", Keywords: []KeywordWithMatchType{{"a", "EXACT"}, {"b", "EXACT"}}})
		})
	if err == nil || !strings.Contains(err.Error(), "1 of 2 item(s) applied") || !strings.Contains(err.Error(), "no error names this item") || !strings.Contains(err.Error(), "created: 41") {
		t.Errorf("error = %v", err)
	}
	err = run(t, "POST AdGroups", `{}`, func(c *BingClient) (WriteResult, error) {
		return runBingCreateAdGroup(t.Context(), c, BingCreateAdGroupArgs{CampaignID: "1", Name: "New"})
	})
	if err == nil || !strings.Contains(err.Error(), "0 of 1 item(s) applied") {
		t.Errorf("error = %v", err)
	}
}

// One explained failure must not hide a second item that got no ID.
func TestBingWrites_UnexplainedMissingID(t *testing.T) {
	c, _ := bingWriteServer(t, map[string]string{"POST Keywords": `{"KeywordIds":["41",null,null],"PartialErrors":[{"ErrorCode":"KeywordTooLong","Code":1,"Index":1}]}`})
	preview, err := runBingDraftKeywords(t.Context(), c, BingDraftKeywordsArgs{AdGroupID: "11", Keywords: []KeywordWithMatchType{{"a", "EXACT"}, {"b", "EXACT"}, {"c", "EXACT"}}})
	if err != nil {
		t.Fatal(err)
	}
	_, err = confirmBing(t.Context(), c, preview)
	if err == nil || !strings.Contains(err.Error(), "1 of 3 item(s) applied; 2 failed") || !strings.Contains(err.Error(), "item 2 — ") {
		t.Errorf("error = %v", err)
	}
}

// An error without a position is reported, but never pinned to an item.
func TestBingWrites_ErrorWithoutPosition(t *testing.T) {
	c, _ := bingWriteServer(t, map[string]string{"POST Keywords": `{"KeywordIds":[null,"41",null],"PartialErrors":[{"ErrorCode":"Vague","Code":1}]}`})
	preview, err := runBingDraftKeywords(t.Context(), c, BingDraftKeywordsArgs{AdGroupID: "11", Keywords: []KeywordWithMatchType{{"a", "EXACT"}, {"b", "EXACT"}, {"c", "EXACT"}}})
	if err != nil {
		t.Fatal(err)
	}
	_, err = confirmBing(t.Context(), c, preview)
	if err == nil {
		t.Fatal("a partial failure must be an error")
	}
	for _, want := range []string{"1 of 3 item(s) applied; 2 failed", "Vague", "item 0 — ", "item 2 — ", "created: 41"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error is missing %q: %v", want, err)
		}
	}
}

// Both confirm paths enforce the bid limit in force now, and clearing a bid is
// checked against the default it falls back to.
func TestBingKeywordBid_LimitAtConfirm(t *testing.T) {
	args := BingUpdateKeywordBidArgs{AdGroupID: "11", KeywordID: "21", NewBid: 2}
	for name, confirm := range map[string]func(*BingClient, string) error{
		"ads confirm": func(c *BingClient, token string) error {
			_, err := runConfirm(t.Context(), c, token)
			return err
		},
		"tool": func(c *BingClient, token string) error {
			again := args
			again.Confirm = token
			_, err := runBingUpdateKeywordBid(t.Context(), c, again)
			return err
		},
	} {
		t.Run(name, func(t *testing.T) {
			c, writes := bingWriteServer(t, nil)
			preview, err := runBingUpdateKeywordBid(t.Context(), c, args)
			if err != nil {
				t.Fatal(err)
			}
			t.Setenv("ADS_MAX_BID_INCREASE_PCT", "20")
			if err := confirm(c, preview.Token); err == nil || !strings.Contains(err.Error(), "ADS_MAX_BID_INCREASE_PCT") || len(*writes) != 0 {
				t.Errorf("a lowered limit must stop the write: %v, writes %+v", err, *writes)
			}
		})
	}
}

func TestBingKeywordBid_ClearOntoHigherDefault(t *testing.T) {
	useTempState(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "/AdGroups/") {
			_, _ = w.Write([]byte(`{"AdGroups":[{"Id":"11","CpcBid":{"Amount":5}}]}`))
			return
		}
		_, _ = w.Write([]byte(`{"Keywords":[{"Id":"21","Text":"shoes","Bid":{"Amount":0.1}}]}`))
	}))
	defer srv.Close()
	_, err := runBingUpdateKeywordBid(t.Context(), newTestBingClient(t, srv), BingUpdateKeywordBidArgs{CampaignID: "1", AdGroupID: "11", KeywordID: "21", ClearBid: true})
	if err == nil || !strings.Contains(err.Error(), "ADS_MAX_BID_INCREASE_PCT") {
		t.Errorf("error = %v", err)
	}
}

func TestBingWrites_RejectBadInput(t *testing.T) {
	c, writes := bingWriteServer(t, nil)
	ctx := t.Context()
	status := func(entityType, id string) func() (WriteResult, error) {
		return func() (WriteResult, error) {
			return runBingPauseEntity(ctx, c, BingEntityActionArgs{EntityType: entityType, EntityID: id})
		}
	}
	campaign := func(change func(*BingDraftCampaignArgs)) func() (WriteResult, error) {
		args := BingDraftCampaignArgs{Name: "Shoes", DailyBudget: 25, Languages: []string{"English"}}
		change(&args)
		return func() (WriteResult, error) { return runBingDraftCampaign(ctx, c, args) }
	}
	rsa := func(change func(*BingDraftRsaArgs)) func() (WriteResult, error) {
		args := BingDraftRsaArgs{AdGroupID: "11", Headlines: []string{"a", "b", "c"}, Descriptions: []string{"a", "b"}, FinalURL: "https://example.com"}
		change(&args)
		return func() (WriteResult, error) { return runBingDraftResponsiveSearchAd(ctx, c, args) }
	}
	bid := func(args BingUpdateKeywordBidArgs) func() (WriteResult, error) {
		args.AdGroupID = "11"
		return func() (WriteResult, error) { return runBingUpdateKeywordBid(ctx, c, args) }
	}
	negatives := func(args BingAddNegativeKeywordsArgs) func() (WriteResult, error) {
		return func() (WriteResult, error) { return runBingAddNegativeKeywords(ctx, c, args) }
	}
	for name, tc := range map[string]struct {
		run  func() (WriteResult, error)
		want string
	}{
		"unknown entity type":     {status("budget", "1"), "invalid entity type"},
		"bare ad group ID":        {status("ad_group", "11"), "campaignId~id"},
		"unknown campaign":        {status("campaign", "404"), "not found"},
		"unknown ad group":        {status("ad_group", "1~404"), "not found"},
		"unknown ad":              {status("ad", "11~404"), "not found"},
		"unknown keyword":         {status("keyword", "11~404"), "not found"},
		"bid jump":                {bid(BingUpdateKeywordBidArgs{KeywordID: "21", NewBid: 3}), "ADS_MAX_BID_INCREASE_PCT"},
		"bid jump over inherited": {bid(BingUpdateKeywordBidArgs{CampaignID: "1", KeywordID: "22", NewBid: 9}), "ADS_MAX_BID_INCREASE_PCT"},
		"inherited bid unknown":   {bid(BingUpdateKeywordBidArgs{KeywordID: "22", NewBid: 0.6}), "pass campaign_id"},
		"clear, default unknown":  {bid(BingUpdateKeywordBidArgs{KeywordID: "21", ClearBid: true}), "pass campaign_id"},
		"ad group without a bid": {func() (WriteResult, error) {
			return runBingUpdateKeywordBid(ctx, c, BingUpdateKeywordBidArgs{CampaignID: "1", AdGroupID: "12", KeywordID: "22", NewBid: 1})
		}, "has no default bid"},
		"no bid":               {bid(BingUpdateKeywordBidArgs{KeywordID: "21"}), "new_bid must be positive"},
		"bid and clear":        {bid(BingUpdateKeywordBidArgs{KeywordID: "21", NewBid: 1, ClearBid: true}), "cannot be combined"},
		"broad negative":       {negatives(BingAddNegativeKeywordsArgs{CampaignID: "1", Keywords: []string{"a"}, MatchType: "BROAD"}), "no broad negatives"},
		"negatives on nothing": {negatives(BingAddNegativeKeywordsArgs{Keywords: []string{"a"}, MatchType: "EXACT"}), "either campaign_id or ad_group_id"},
		"negatives on both":    {negatives(BingAddNegativeKeywordsArgs{CampaignID: "1", AdGroupID: "11", Keywords: []string{"a"}, MatchType: "EXACT"}), "either campaign_id or ad_group_id"},
		"no negatives":         {negatives(BingAddNegativeKeywordsArgs{CampaignID: "1", MatchType: "EXACT"}), "at least one keyword"},
		"long keyword":         {negatives(BingAddNegativeKeywordsArgs{CampaignID: "1", Keywords: []string{strings.Repeat("a", 101)}, MatchType: "EXACT"}), "100 character limit"},
		"remove unknown keyword": {func() (WriteResult, error) {
			return runBingRemoveKeywords(ctx, c, BingRemoveKeywordsArgs{AdGroupID: "11", KeywordIDs: []string{"404"}})
		}, "no keyword with ID 404"},
		"ad group without a language": {func() (WriteResult, error) {
			return runBingCreateAdGroup(ctx, c, BingCreateAdGroupArgs{CampaignID: "5", Name: "New"})
		}, "pass language"},
		"budget over the cap":       {campaign(func(a *BingDraftCampaignArgs) { a.DailyBudget = 500 }), "ADS_MAX_DAILY_BUDGET"},
		"no budget":                 {campaign(func(a *BingDraftCampaignArgs) { a.DailyBudget = 0 }), "daily_budget must be positive"},
		"no language":               {campaign(func(a *BingDraftCampaignArgs) { a.Languages = nil }), "language is required"},
		"unknown strategy":          {campaign(func(a *BingDraftCampaignArgs) { a.BiddingStrategy = "TARGET_ROAS" }), "invalid bidding strategy"},
		"target CPA, wrong bidding": {campaign(func(a *BingDraftCampaignArgs) { a.TargetCPA = 5 }), "MAXIMIZE_CONVERSIONS"},
		"bad location":              {campaign(func(a *BingDraftCampaignArgs) { a.LocationIDs = []string{"US"} }), "location_ids"},
		"too few headlines":         {rsa(func(a *BingDraftRsaArgs) { a.Headlines = a.Headlines[:2] }), "3-15 headlines"},
		"long headline":             {rsa(func(a *BingDraftRsaArgs) { a.Headlines[0] = strings.Repeat("a", 31) }), "30 character limit"},
		"too few descriptions":      {rsa(func(a *BingDraftRsaArgs) { a.Descriptions = a.Descriptions[:1] }), "2-4 descriptions"},
		"URL without a scheme":      {rsa(func(a *BingDraftRsaArgs) { a.FinalURL = "example.com" }), "http"},
		"path2 alone":               {rsa(func(a *BingDraftRsaArgs) { a.Path2 = "x" }), "path2 needs path1"},
	} {
		t.Run(name, func(t *testing.T) {
			res, err := tc.run()
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("result %+v, error %v, want %q", res, err, tc.want)
			}
		})
	}
	if len(*writes) != 0 {
		t.Errorf("rejected input reached the API: %+v", *writes)
	}
}

// Every write tool must honour the block list, on preview and on confirm.
func TestBingWrites_HonourBlockedOperations(t *testing.T) {
	c, _ := bingWriteServer(t, nil)
	ctx := t.Context()
	for tool, run := range map[string]func() (WriteResult, error){
		"pause_entity":          func() (WriteResult, error) { return runBingPauseEntity(ctx, c, BingEntityActionArgs{}) },
		"enable_entity":         func() (WriteResult, error) { return runBingEnableEntity(ctx, c, BingEntityActionArgs{}) },
		"draft_keywords":        func() (WriteResult, error) { return runBingDraftKeywords(ctx, c, BingDraftKeywordsArgs{}) },
		"remove_keywords":       func() (WriteResult, error) { return runBingRemoveKeywords(ctx, c, BingRemoveKeywordsArgs{}) },
		"update_keyword_bid":    func() (WriteResult, error) { return runBingUpdateKeywordBid(ctx, c, BingUpdateKeywordBidArgs{}) },
		"add_negative_keywords": func() (WriteResult, error) { return runBingAddNegativeKeywords(ctx, c, BingAddNegativeKeywordsArgs{}) },
		"remove_negative_keywords": func() (WriteResult, error) {
			return runBingRemoveNegativeKeywords(ctx, c, BingRemoveNegativeKeywordsArgs{})
		},
		"draft_campaign":             func() (WriteResult, error) { return runBingDraftCampaign(ctx, c, BingDraftCampaignArgs{}) },
		"create_ad_group":            func() (WriteResult, error) { return runBingCreateAdGroup(ctx, c, BingCreateAdGroupArgs{}) },
		"draft_responsive_search_ad": func() (WriteResult, error) { return runBingDraftResponsiveSearchAd(ctx, c, BingDraftRsaArgs{}) },
	} {
		t.Setenv("ADS_BLOCKED_OPS", tool)
		if _, err := run(); err == nil || !strings.Contains(err.Error(), "blocked") {
			t.Errorf("%s ignored the block list: %v", tool, err)
		}
	}
}

func TestCLI_BingWrites(t *testing.T) {
	c, writes := bingWriteServer(t, nil)
	clearBingEnv(t)
	t.Setenv("BING_ADS_API_BASE_URL", c.cfg.BaseURL)
	t.Setenv("BING_ADS_ACCOUNT_ID", "123456")
	for command, want := range map[string]string{
		"pause --type campaign --id 1":                                           "Paused",
		"enable --type keyword --id 11~22":                                       "Active",
		"keywords add --ad-group-id 11 --keyword trainers|EXACT":                 "trainers (Exact)",
		"keywords remove --ad-group-id 11 --keyword-id 21":                       "REMOVE 1",
		"bidding set-keyword-bid --ad-group-id 11 --keyword-id 21 --new-bid 1.5": "1.50",
		"negative-keywords add --campaign-id 1 --keyword free":                   "phrase negative",
		"negative-keywords remove --campaign-id 1 --negative-keyword-id 9":       "REMOVE 1",
		"campaign create --name Shoes --daily-budget 25 --language English":      "WHOLE WORLD",
		"adgroup create --campaign-id 1 --name New":                              "lowest bid",
		"ad draft-rsa --ad-group-id 11 --headline a --headline b --headline c --description a --description b --final-url https://example.com": "a | b | c",
	} {
		out, err := runCLI(t, append([]string{"bing"}, strings.Fields(command)...)...)
		if err != nil {
			t.Errorf("%s: %v\n%s", command, err, out)
			continue
		}
		if !strings.Contains(out, want) || !strings.Contains(out, "confirm_token") {
			t.Errorf("%s: output missing %q or a token:\n%s", command, want, out)
		}
	}
	if len(*writes) != 0 {
		t.Errorf("a preview wrote to the API: %+v", *writes)
	}
}
