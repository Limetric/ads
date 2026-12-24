package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"testing"
)

// Conversion actions served by appBiddingServer. Their resource names belong to
// a manager account (9), as with cross-account conversion tracking.
var appTestConversionActions = map[string]struct{ category, status, kind, appID string }{
	"11": {"DOWNLOAD", "ENABLED", "GOOGLE_PLAY_DOWNLOAD", "app.cloudmount"},
	"12": {"DOWNLOAD", "ENABLED", "FIREBASE_ANDROID_FIRST_OPEN", "app.cloudmount"},
	"21": {"PURCHASE", "ENABLED", "GOOGLE_PLAY_IN_APP_PURCHASE", "app.cloudmount"},
	"22": {"SIGNUP", "ENABLED", "FIREBASE_ANDROID_CUSTOM", "app.cloudmount"},
	"31": {"PURCHASE", "REMOVED", "FIREBASE_ANDROID_CUSTOM", "app.cloudmount"},
	"41": {"PURCHASE", "ENABLED", "WEBPAGE", ""},
	"42": {"PURCHASE", "ENABLED", "FIREBASE_ANDROID_CUSTOM", "com.other.app"},
}

func appActionName(id string) string { return "customers/9/conversionActions/" + id }

type appTestCampaign struct {
	channel, subType, goal, strategy string
	cpa, roas                        float64
	actions                          []string
}

func appBiddingServer(t *testing.T, campaign appTestCampaign, mutate *map[string]any) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if strings.HasSuffix(r.URL.Path, "googleAds:mutate") {
			if err := decodeJSONBody(r, mutate); err != nil {
				t.Errorf("decode mutate: %v", err)
			}
			_, _ = w.Write([]byte(`{"mutateOperationResponses":[{}]}`))
			return
		}
		var request struct{ Query string }
		if err := decodeJSONBody(r, &request); err != nil {
			t.Errorf("decode search: %v", err)
		}
		var results []any
		if strings.Contains(request.Query, "FROM conversion_action") {
			for id, a := range appTestConversionActions {
				if strings.Contains(request.Query, id) {
					results = append(results, map[string]any{"conversionAction": map[string]any{
						"id": id, "name": "action " + id, "category": a.category, "status": a.status, "type": a.kind, "appId": a.appID,
						"resourceName": appActionName(id),
					}})
				}
			}
		} else {
			for _, field := range []string{"advertising_channel_sub_type", "app_campaign_setting.app_id", "target_cpa.target_cpa_micros", "target_roas.target_roas", "selective_optimization.conversion_actions"} {
				if !strings.Contains(request.Query, field) {
					t.Errorf("campaign query %q missing %q", request.Query, field)
				}
			}
			var names []string
			for _, id := range campaign.actions {
				names = append(names, appActionName(id))
			}
			row := map[string]any{
				"biddingStrategyType":       campaign.strategy,
				"advertisingChannelType":    campaign.channel,
				"advertisingChannelSubType": campaign.subType,
				"appCampaignSetting":        map[string]any{"biddingStrategyGoalType": campaign.goal, "appId": "app.cloudmount"},
				"selectiveOptimization":     map[string]any{"conversionActions": names},
			}
			if campaign.cpa != 0 {
				row["targetCpa"] = map[string]any{"targetCpaMicros": microsString(dollarsToMicros(campaign.cpa))}
			}
			if campaign.roas != 0 {
				row["targetRoas"] = map[string]any{"targetRoas": campaign.roas}
			}
			results = []any{map[string]any{"campaign": row}}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"results": results})
	}))
}

func appCampaignAt(goalType string) appTestCampaign {
	c := appTestCampaign{channel: "MULTI_CHANNEL", subType: "APP_CAMPAIGN", goal: goalType}
	b, _ := appBiddingByGoalType(goalType)
	c.strategy = b.Strategy
	switch b.Strategy {
	case "TARGET_CPA":
		c.cpa = 2
	case "TARGET_ROAS":
		c.roas = 3
	}
	if b.Goal != appGoalInstalls {
		c.actions = []string{"21"}
	}
	return c
}

func TestUpdateCampaign_AppBidding(t *testing.T) {
	const (
		installs       = "OPTIMIZE_INSTALLS_TARGET_INSTALL_COST"
		installsOpen   = "OPTIMIZE_INSTALLS_WITHOUT_TARGET_INSTALL_COST"
		installsInApp  = "OPTIMIZE_IN_APP_CONVERSIONS_TARGET_INSTALL_COST"
		inApp          = "OPTIMIZE_IN_APP_CONVERSIONS_TARGET_CONVERSION_COST"
		inAppOpen      = "OPTIMIZE_IN_APP_CONVERSIONS_WITHOUT_TARGET_CPA"
		value          = "OPTIMIZE_RETURN_ON_ADVERTISING_SPEND"
		valueOpen      = "OPTIMIZE_TOTAL_VALUE_WITHOUT_TARGET_ROAS"
		actionsMask    = "selectiveOptimization.conversionActions"
		goalMask       = "appCampaignSetting.biddingStrategyGoalType"
		cpaMask        = "targetCpa.targetCpaMicros"
		roasMask       = "targetRoas.targetRoas"
		openMask       = "maximizeConversions.targetCpaMicros"
		openValueMask  = "maximizeConversionValue.targetRoas"
		noChangesError = "no changes specified"
	)
	cpa := func(micros string) map[string]any { return map[string]any{"targetCpaMicros": micros} }
	goal := func(g string) map[string]any { return map[string]any{"biddingStrategyGoalType": g} }
	actions := func(ids ...string) map[string]any {
		var names []any
		for _, id := range ids {
			names = append(names, appActionName(id))
		}
		return map[string]any{"conversionActions": names}
	}
	engagement := appCampaignAt(inApp)
	engagement.subType = appEngagementSubType
	unavailable := appCampaignAt(inApp)
	unavailable.actions = []string{"99"}

	for _, tc := range []struct {
		name     string
		campaign appTestCampaign
		args     UpdateCampaignArgs
		want     map[string]any // campaign update without resourceName
		mask     []string
		preview  []string
		err      string
	}{
		{
			name: "target CPI returns to an untargeted install campaign", campaign: appCampaignAt(installsOpen),
			args: UpdateCampaignArgs{TargetCPA: 1.5},
			want: map[string]any{"targetCpa": cpa("1500000"), "appCampaignSetting": goal(installs)}, mask: []string{cpaMask, goalMask},
			preview: []string{"installs without a target CPI → installs with target CPI 1.5"},
		},
		{
			name: "explicit TARGET_CPA does the same", campaign: appCampaignAt(installsOpen),
			args: UpdateCampaignArgs{BiddingStrategy: "TARGET_CPA", TargetCPA: 1.5},
			want: map[string]any{"targetCpa": cpa("1500000"), "appCampaignSetting": goal(installs)}, mask: []string{cpaMask, goalMask},
		},
		{
			name: "new target value leaves the goal alone", campaign: appCampaignAt(installs),
			args: UpdateCampaignArgs{TargetCPA: 3},
			want: map[string]any{"targetCpa": cpa("3000000")}, mask: []string{cpaMask},
			preview: []string{"installs with target CPI 2 → installs with target CPI 3"},
		},
		{
			name: "installs to in-app actions", campaign: appCampaignAt(installs),
			args: UpdateCampaignArgs{AppGoal: "in-app-actions", TargetCPA: 5, ConversionActions: []string{"21", "customers/9/conversionActions/11"}},
			want: map[string]any{"targetCpa": cpa("5000000"), "appCampaignSetting": goal(inApp), "selectiveOptimization": actions("21", "11")},
			mask: []string{cpaMask, goalMask, actionsMask},
			preview: []string{
				"installs with target CPI 2 → in-app-actions with target CPA 5",
				`conversion actions none → "action 21" (ID 21) + "action 11" (ID 11)`,
			},
		},
		{
			name: "a target CPI is not reused as a target CPA", campaign: appCampaignAt(installs),
			args:    UpdateCampaignArgs{AppGoal: "IN_APP_ACTIONS", ConversionActions: []string{"21"}},
			want:    map[string]any{"maximizeConversions": map[string]any{}, "appCampaignSetting": goal(inAppOpen), "selectiveOptimization": actions("21")},
			mask:    []string{openMask, goalMask, actionsMask},
			preview: []string{"installs with target CPI 2 → in-app-actions without a target CPA"},
		},
		{
			name: "target CPI carries over between install goals", campaign: appCampaignAt(installs),
			args:    UpdateCampaignArgs{AppGoal: "installs-with-in-app-action", ConversionActions: []string{"21"}},
			want:    map[string]any{"appCampaignSetting": goal(installsInApp), "selectiveOptimization": actions("21")},
			mask:    []string{goalMask, actionsMask},
			preview: []string{"→ installs-with-in-app-action with target CPI 2"},
		},
		{
			name: "install with in-app action needs a target", campaign: appCampaignAt(installsOpen),
			args: UpdateCampaignArgs{AppGoal: "installs-with-in-app-action", ConversionActions: []string{"21"}},
			err:  "pass the target",
		},
		{
			name: "install with in-app action takes exactly one", campaign: appCampaignAt(installs),
			args: UpdateCampaignArgs{AppGoal: "installs-with-in-app-action", ConversionActions: []string{"21", "22"}},
			err:  "exactly one in-app conversion action",
		},
		{
			name: "in-app value with a ROAS target", campaign: appCampaignAt(inApp),
			args: UpdateCampaignArgs{AppGoal: "in-app-value", TargetROAS: 2.5},
			want: map[string]any{"targetRoas": map[string]any{"targetRoas": 2.5}, "appCampaignSetting": goal(value)},
			mask: []string{roasMask, goalMask},
		},
		{
			name: "in-app value without a target", campaign: appCampaignAt(inApp),
			args: UpdateCampaignArgs{AppGoal: "in-app-value"},
			want: map[string]any{"maximizeConversionValue": map[string]any{}, "appCampaignSetting": goal(valueOpen)},
			mask: []string{openValueMask, goalMask},
		},
		{
			name: "clearing the ROAS target", campaign: appCampaignAt(value),
			args: UpdateCampaignArgs{ClearTargetROAS: true},
			want: map[string]any{"maximizeConversionValue": map[string]any{}, "appCampaignSetting": goal(valueOpen)},
			mask: []string{openValueMask, goalMask},
		},
		{
			name: "clearing the CPA target", campaign: appCampaignAt(inApp),
			args: UpdateCampaignArgs{ClearTargetCPA: true},
			want: map[string]any{"maximizeConversions": map[string]any{}, "appCampaignSetting": goal(inAppOpen)},
			mask: []string{openMask, goalMask},
		},
		{
			name: "Maximize conversions removes the in-app target", campaign: appCampaignAt(inApp),
			args: UpdateCampaignArgs{BiddingStrategy: "MAXIMIZE_CONVERSIONS"},
			want: map[string]any{"maximizeConversions": map[string]any{}, "appCampaignSetting": goal(inAppOpen)},
			mask: []string{openMask, goalMask},
		},
		{
			name: "install with in-app action cannot lose its target", campaign: appCampaignAt(installsInApp),
			args: UpdateCampaignArgs{ClearTargetCPA: true},
			err:  "bids toward a target cost per install",
		},
		{
			name: "conversion actions alone keep the bidding", campaign: appCampaignAt(inApp),
			args: UpdateCampaignArgs{ConversionActions: []string{"22"}},
			want: map[string]any{"selectiveOptimization": actions("22")}, mask: []string{actionsMask},
			preview: []string{`conversion actions "action 21" (ID 21) → "action 22" (ID 22)`},
		},
		{
			name: "an unavailable action can be replaced", campaign: unavailable,
			args: UpdateCampaignArgs{ConversionActions: []string{"22"}},
			want: map[string]any{"selectiveOptimization": actions("22")}, mask: []string{actionsMask},
			preview: []string{`conversion actions unavailable action (ID 99) → "action 22" (ID 22)`},
		},
		{
			name: "an unavailable action can be cleared", campaign: unavailable,
			args:    UpdateCampaignArgs{AppGoal: "installs", TargetCPA: 1, ClearConversionActions: true},
			want:    map[string]any{"targetCpa": cpa("1000000"), "appCampaignSetting": goal(installs)},
			mask:    []string{cpaMask, goalMask, actionsMask},
			preview: []string{"conversion actions unavailable action (ID 99) → none"},
		},
		{
			name: "an unavailable action cannot carry over to a new goal", campaign: unavailable,
			args: UpdateCampaignArgs{AppGoal: "in-app-value"},
			err:  "conversion action 99 was not found",
		},
		{
			name: "restating the goal keeps the target", campaign: appCampaignAt(installs),
			args: UpdateCampaignArgs{AppGoal: "installs"},
			err:  noChangesError,
		},
		{
			name: "leaving an in-app goal needs the list dealt with", campaign: appCampaignAt(inApp),
			args: UpdateCampaignArgs{AppGoal: "installs", TargetCPA: 1},
			err:  "clear_conversion_actions",
		},
		{
			name: "clearing the list on the way to installs", campaign: appCampaignAt(inApp),
			args: UpdateCampaignArgs{AppGoal: "installs", TargetCPA: 1, ClearConversionActions: true},
			want: map[string]any{"targetCpa": cpa("1000000"), "appCampaignSetting": goal(installs)},
			mask: []string{cpaMask, goalMask, actionsMask},
		},
		{
			name: "in-app goal without actions", campaign: appCampaignAt(installs),
			args: UpdateCampaignArgs{AppGoal: "in-app-actions"},
			err:  "at least one in-app conversion action",
		},
		{
			name: "two download actions", campaign: appCampaignAt(installs),
			args: UpdateCampaignArgs{ConversionActions: []string{"11", "12"}},
			err:  "at most one download",
		},
		{
			name: "removed action", campaign: appCampaignAt(inApp),
			args: UpdateCampaignArgs{ConversionActions: []string{"31"}},
			err:  "is removed",
		},
		{
			name: "web action", campaign: appCampaignAt(inApp),
			args: UpdateCampaignArgs{ConversionActions: []string{"41"}},
			err:  "does not measure an app",
		},
		{
			name: "another app's action", campaign: appCampaignAt(inApp),
			args: UpdateCampaignArgs{ConversionActions: []string{"42"}},
			err:  "belongs to app com.other.app",
		},
		{
			name: "unknown action", campaign: appCampaignAt(inApp),
			args: UpdateCampaignArgs{ConversionActions: []string{"99"}},
			err:  "was not found",
		},
		{
			name: "ROAS target on an install campaign", campaign: appCampaignAt(installs),
			args: UpdateCampaignArgs{TargetROAS: 2},
			err:  "set app_goal",
		},
		{
			name: "value strategy on an install campaign", campaign: appCampaignAt(installs),
			args: UpdateCampaignArgs{BiddingStrategy: "MAXIMIZE_CONVERSION_VALUE"},
			err:  "pass app_goal",
		},
		{
			name: "strategy App campaigns do not have", campaign: appCampaignAt(installs),
			args: UpdateCampaignArgs{BiddingStrategy: "MANUAL_CPC"},
			err:  "an App campaign does not bid with MANUAL_CPC",
		},
		{
			name: "engagement campaign cannot chase installs", campaign: engagement,
			args: UpdateCampaignArgs{AppGoal: "installs", TargetCPA: 1},
			err:  "engagement",
		},
		{
			name: "engagement campaign keeps its target", campaign: engagement,
			args: UpdateCampaignArgs{ClearTargetCPA: true},
			err:  "engagement",
		},
		{
			name: "engagement campaign takes no download action", campaign: engagement,
			args: UpdateCampaignArgs{ConversionActions: []string{"21", "11"}},
			err:  "cannot optimize for a download",
		},
		{
			name: "pre-registration goal is fixed", campaign: appTestCampaign{channel: "MULTI_CHANNEL", goal: "OPTIMIZE_PRE_REGISTRATION_CONVERSION_VOLUME", strategy: "TARGET_CPA"},
			args: UpdateCampaignArgs{AppGoal: "installs"},
			err:  "pre-registration",
		},
		{
			name: "pre-registration target can still move", campaign: appTestCampaign{channel: "MULTI_CHANNEL", goal: "OPTIMIZE_PRE_REGISTRATION_CONVERSION_VOLUME", strategy: "TARGET_CPA"},
			args: UpdateCampaignArgs{TargetCPA: 1},
			want: map[string]any{"targetCpa": cpa("1000000")}, mask: []string{cpaMask},
		},
		{
			name: "not an App campaign", campaign: appTestCampaign{channel: "SEARCH", strategy: "TARGET_CPA"},
			args: UpdateCampaignArgs{AppGoal: "installs"},
			err:  "is not an App campaign",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			useTempState(t)
			var mutateBody map[string]any
			srv := appBiddingServer(t, tc.campaign, &mutateBody)
			defer srv.Close()
			c := newTestClient(t, srv)

			args := tc.args
			args.CustomerID, args.CampaignID = "1", "5"
			preview, err := runUpdateCampaign(t.Context(), c, args)
			if tc.err != "" {
				if err == nil || !strings.Contains(err.Error(), tc.err) {
					t.Fatalf("err = %v, want it to contain %q", err, tc.err)
				}
				return
			}
			if err != nil {
				t.Fatalf("preview: %v", err)
			}
			for _, want := range tc.preview {
				if !strings.Contains(preview.Preview, want) {
					t.Errorf("preview %q missing %q", preview.Preview, want)
				}
			}
			if _, err := runUpdateCampaign(t.Context(), c, UpdateCampaignArgs{Confirm: preview.Token}); err != nil {
				t.Fatalf("confirm: %v", err)
			}
			update, mask := campaignUpdateOp(t, mutateBody)
			tc.want["resourceName"] = "customers/1/campaigns/5"
			if !reflect.DeepEqual(update, tc.want) {
				t.Errorf("update = %#v\nwant %#v", update, tc.want)
			}
			got := strings.Split(mask, ",")
			slices.Sort(got)
			slices.Sort(tc.mask)
			if !slices.Equal(got, tc.mask) {
				t.Errorf("updateMask = %q, want %v", mask, tc.mask)
			}
		})
	}
}

func TestUpdateCampaign_AppArgumentsRejectedBeforeLookup(t *testing.T) {
	for _, tc := range []struct {
		name string
		args UpdateCampaignArgs
		err  string
	}{
		{"unknown goal", UpdateCampaignArgs{AppGoal: "downloads"}, "unsupported app_goal"},
		{"list and clear", UpdateCampaignArgs{ConversionActions: []string{"1"}, ClearConversionActions: true}, "cannot be combined"},
		{"not an ID", UpdateCampaignArgs{ConversionActions: []string{"first_open"}}, "plain numeric ID"},
		{"other resource", UpdateCampaignArgs{ConversionActions: []string{"customers/1/campaigns/2"}}, "not a conversion action resource name"},
		{"listed twice", UpdateCampaignArgs{ConversionActions: []string{"1", "customers/9/conversionActions/1"}}, "more than once"},
		{"goal and strategy", UpdateCampaignArgs{AppGoal: "installs", BiddingStrategy: "TARGET_CPA", TargetCPA: 1}, "drop bidding_strategy"},
		{"goal and portfolio", UpdateCampaignArgs{AppGoal: "installs", PortfolioStrategyID: "3"}, "portfolio"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			useTempState(t)
			args := tc.args
			args.CustomerID, args.CampaignID = "1", "5"
			// A nil client would fail any lookup with a different message.
			_, err := runUpdateCampaign(t.Context(), &Client{}, args)
			if err == nil || !strings.Contains(err.Error(), tc.err) {
				t.Fatalf("err = %v, want it to contain %q", err, tc.err)
			}
		})
	}
}

func TestCreateAppCampaign_Goals(t *testing.T) {
	for _, tc := range []struct {
		name     string
		set      func(*CreateAppCampaignArgs)
		goalType string
		field    string
		actions  []string
		err      string
	}{
		{name: "default", set: func(*CreateAppCampaignArgs) {}, goalType: "OPTIMIZE_INSTALLS_TARGET_INSTALL_COST", field: "targetCpa"},
		{name: "installs without target", set: func(a *CreateAppCampaignArgs) { a.AppGoal, a.TargetCPI = "installs", 0 }, goalType: "OPTIMIZE_INSTALLS_WITHOUT_TARGET_INSTALL_COST", field: "maximizeConversions"},
		{name: "installs with in-app action", set: func(a *CreateAppCampaignArgs) {
			a.AppGoal, a.ConversionActions = "installs-with-in-app-action", []string{"21", "11"}
		}, goalType: "OPTIMIZE_IN_APP_CONVERSIONS_TARGET_INSTALL_COST", field: "targetCpa", actions: []string{"21", "11"}},
		{name: "in-app actions", set: func(a *CreateAppCampaignArgs) {
			a.AppGoal, a.TargetCPI, a.TargetCPA, a.ConversionActions = "in-app-actions", 0, 4, []string{"21"}
		}, goalType: "OPTIMIZE_IN_APP_CONVERSIONS_TARGET_CONVERSION_COST", field: "targetCpa", actions: []string{"21"}},
		{name: "in-app value", set: func(a *CreateAppCampaignArgs) {
			a.AppGoal, a.TargetCPI, a.TargetROAS, a.ConversionActions = "in-app-value", 0, 3, []string{"21"}
		}, goalType: "OPTIMIZE_RETURN_ON_ADVERTISING_SPEND", field: "targetRoas", actions: []string{"21"}},
		{name: "in-app value without target", set: func(a *CreateAppCampaignArgs) {
			a.AppGoal, a.TargetCPI, a.ConversionActions = "in-app-value", 0, []string{"21"}
		}, goalType: "OPTIMIZE_TOTAL_VALUE_WITHOUT_TARGET_ROAS", field: "maximizeConversionValue", actions: []string{"21"}},
		{name: "no goal and no target", set: func(a *CreateAppCampaignArgs) { a.TargetCPI = 0 }, err: "target_cpi must be greater than zero"},
		{name: "wrong target for goal", set: func(a *CreateAppCampaignArgs) { a.AppGoal, a.ConversionActions = "in-app-actions", []string{"21"} }, err: "not a target CPI"},
		{name: "target_cpa without goal", set: func(a *CreateAppCampaignArgs) { a.TargetCPA = 1 }, err: "not a target CPA"},
		{name: "in-app goal without actions", set: func(a *CreateAppCampaignArgs) { a.AppGoal, a.TargetCPI = "in-app-actions", 0 }, err: "at least one in-app conversion action"},
		{name: "removed action", set: func(a *CreateAppCampaignArgs) { a.ConversionActions = []string{"31"} }, err: "is removed"},
		{name: "another app's action", set: func(a *CreateAppCampaignArgs) { a.ConversionActions = []string{"42"} }, err: "belongs to app com.other.app"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			useTempState(t)
			var mutateBody map[string]any
			srv := appBiddingServer(t, appTestCampaign{}, &mutateBody)
			defer srv.Close()
			c := newTestClient(t, srv)

			args := validAppCampaignArgs()
			tc.set(&args)
			preview, err := runCreateAppCampaign(t.Context(), c, args)
			if tc.err != "" {
				if err == nil || !strings.Contains(err.Error(), tc.err) {
					t.Fatalf("err = %v, want it to contain %q", err, tc.err)
				}
				return
			}
			if err != nil {
				t.Fatalf("preview: %v", err)
			}
			args.Confirm = preview.Token
			if _, err := runCreateAppCampaign(t.Context(), c, args); err != nil {
				t.Fatalf("apply: %v", err)
			}
			ops, _ := mutateBody["mutateOperations"].([]any)
			campaign := opCreate(t, ops[1].(map[string]any), "campaignOperation")
			setting := campaign["appCampaignSetting"].(map[string]any)
			if setting["biddingStrategyGoalType"] != tc.goalType {
				t.Errorf("goal type = %v, want %s", setting["biddingStrategyGoalType"], tc.goalType)
			}
			for _, field := range []string{"targetCpa", "targetRoas", "maximizeConversions", "maximizeConversionValue"} {
				if _, present := campaign[field]; present != (field == tc.field) {
					t.Errorf("campaign %s present=%v, want bidding field %s only", field, present, tc.field)
				}
			}
			var got []string
			if selective, ok := campaign["selectiveOptimization"].(map[string]any); ok {
				for _, name := range selective["conversionActions"].([]any) {
					got = append(got, name.(string))
				}
			}
			var want []string
			for _, id := range tc.actions {
				want = append(want, appActionName(id))
			}
			if !slices.Equal(got, want) {
				t.Errorf("conversion actions = %v, want %v", got, want)
			}
		})
	}
}
