package main

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
)

// This file holds what an App campaign bids on. Unlike every other campaign
// type, the choice is spread over three campaign fields that have to agree:
// app_campaign_setting.bidding_strategy_goal_type, the bidding oneof, and
// selective_optimization.conversion_actions. Google rejects a mutate that moves
// one and leaves another behind, so create and update both derive all three
// from the same table. Campaign conversion goals do not apply to App campaigns.
// https://developers.google.com/google-ads/api/docs/app-campaigns/create-campaign

// The values of app_goal: what the campaign optimizes for, independent of
// whether it bids toward a target.
const (
	appGoalInstalls          = "installs"
	appGoalInstallsWithInApp = "installs-with-in-app-action"
	appGoalInAppActions      = "in-app-actions"
	appGoalInAppValue        = "in-app-value"
)

const appEngagementSubType = "APP_CAMPAIGN_FOR_ENGAGEMENT"

// appTargetKind is what a goal's target measures. A target carries over to a
// new goal only when the new goal measures the same thing: a cost per install
// reused as a cost per in-app action would be a different bid.
type appTargetKind int

const (
	appTargetCPI appTargetKind = iota
	appTargetCPA
	appTargetROAS
)

func (k appTargetKind) String() string {
	return [...]string{"target CPI", "target CPA", "target ROAS"}[k]
}

func appGoalTargetKind(goal string) appTargetKind {
	switch goal {
	case appGoalInAppActions:
		return appTargetCPA
	case appGoalInAppValue:
		return appTargetROAS
	default:
		return appTargetCPI
	}
}

// appBidding is one row of Google's App campaign goal table: the goal type and
// the bidding strategy that has to accompany it.
type appBidding struct {
	Goal     string
	Targeted bool
	GoalType string
	Strategy string
}

var appBiddings = []appBidding{
	{appGoalInstalls, true, "OPTIMIZE_INSTALLS_TARGET_INSTALL_COST", "TARGET_CPA"},
	{appGoalInstalls, false, "OPTIMIZE_INSTALLS_WITHOUT_TARGET_INSTALL_COST", "MAXIMIZE_CONVERSIONS"},
	{appGoalInstallsWithInApp, true, "OPTIMIZE_IN_APP_CONVERSIONS_TARGET_INSTALL_COST", "TARGET_CPA"},
	{appGoalInAppActions, true, "OPTIMIZE_IN_APP_CONVERSIONS_TARGET_CONVERSION_COST", "TARGET_CPA"},
	{appGoalInAppActions, false, "OPTIMIZE_IN_APP_CONVERSIONS_WITHOUT_TARGET_CPA", "MAXIMIZE_CONVERSIONS"},
	{appGoalInAppValue, true, "OPTIMIZE_RETURN_ON_ADVERTISING_SPEND", "TARGET_ROAS"},
	{appGoalInAppValue, false, "OPTIMIZE_TOTAL_VALUE_WITHOUT_TARGET_ROAS", "MAXIMIZE_CONVERSION_VALUE"},
}

func parseAppGoal(value string) (string, error) {
	goal := strings.ReplaceAll(strings.ToLower(strings.TrimSpace(value)), "_", "-")
	switch goal {
	case "", appGoalInstalls, appGoalInstallsWithInApp, appGoalInAppActions, appGoalInAppValue:
		return goal, nil
	}
	return "", fmt.Errorf("unsupported app_goal %q — use one of %s, %s, %s, %s", value,
		appGoalInstalls, appGoalInstallsWithInApp, appGoalInAppActions, appGoalInAppValue)
}

func appBiddingFor(goal string, targeted bool) (appBidding, error) {
	for _, b := range appBiddings {
		if b.Goal == goal && b.Targeted == targeted {
			return b, nil
		}
	}
	return appBidding{}, fmt.Errorf("app_goal %s bids toward a target cost per install — pass the target", goal)
}

func appBiddingByGoalType(goalType string) (appBidding, bool) {
	for _, b := range appBiddings {
		if b.GoalType == goalType {
			return b, true
		}
	}
	return appBidding{}, false
}

func checkAppEngagementBidding(b appBidding) error {
	if b.Targeted && (b.Goal == appGoalInAppActions || b.Goal == appGoalInAppValue) {
		return nil
	}
	return fmt.Errorf("an App engagement campaign bids only toward %s with a target CPA, or %s with a target ROAS", appGoalInAppActions, appGoalInAppValue)
}

// parseConversionActionRefs accepts numeric conversion action IDs or full
// resource names and returns the IDs.
func parseConversionActionRefs(values []string) ([]string, error) {
	ids := make([]string, 0, len(values))
	for _, value := range values {
		id := strings.TrimSpace(value)
		if strings.Contains(id, "/") {
			if !strings.Contains(id, "/conversionActions/") {
				return nil, fmt.Errorf("conversion_actions %q is not a conversion action resource name — pass the numeric ID or customers/<customer_id>/conversionActions/<id>", value)
			}
			id = id[strings.LastIndex(id, "/")+1:]
		}
		id, err := numericID("conversion_actions", id)
		if err != nil {
			return nil, err
		}
		if slices.Contains(ids, id) {
			return nil, fmt.Errorf("conversion action %s is listed more than once in conversion_actions", id)
		}
		ids = append(ids, id)
	}
	return ids, nil
}

type appConversionAction struct {
	ID           string
	Name         string
	Category     string
	Status       string
	ResourceName string
	Type         string
	AppID        string
}

// found reports whether the lookup returned the action. One already on a
// campaign can be out of reach, such as after conversion tracking moved to
// another account.
func (a appConversionAction) found() bool { return a.ResourceName != "" }

func (a appConversionAction) label() string {
	if !a.found() {
		return fmt.Sprintf("unavailable action (ID %s)", a.ID)
	}
	return fmt.Sprintf("%q (ID %s)", a.Name, a.ID)
}

// requireConversionActions refuses a list the campaign would keep or gain that
// holds an action the lookup did not return.
func requireConversionActions(actions []appConversionAction, customerID string) error {
	for _, a := range actions {
		if !a.found() {
			return fmt.Errorf("conversion action %s was not found in customer %s — list the available ones with `ads google conversions` and set conversion_actions", a.ID, customerID)
		}
	}
	return nil
}

// fetchAppConversionActions resolves IDs, in the order given; one the API does
// not return keeps only its ID. The resource name comes from the API because
// with cross-account conversion tracking the action belongs to the manager
// account, not to the campaign's.
func fetchAppConversionActions(ctx context.Context, c *Client, customerID string, ids []string) ([]appConversionAction, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	if c == nil {
		return nil, fmt.Errorf("could not look up conversion actions: Google Ads client is unavailable")
	}
	rows, err := c.Search(ctx, customerID, fmt.Sprintf("SELECT conversion_action.id, conversion_action.name, conversion_action.category, "+
		"conversion_action.status, conversion_action.resource_name, conversion_action.type, conversion_action.app_id "+
		"FROM conversion_action WHERE conversion_action.id IN (%s)", strings.Join(ids, ", ")))
	if err != nil {
		return nil, fmt.Errorf("look up conversion actions: %w", err)
	}
	found := map[string]appConversionAction{}
	for _, raw := range rows {
		var row struct {
			ConversionAction struct {
				ID           any    `json:"id"`
				Name         string `json:"name"`
				Category     string `json:"category"`
				Status       string `json:"status"`
				ResourceName string `json:"resourceName"`
				Type         string `json:"type"`
				AppID        string `json:"appId"`
			} `json:"conversionAction"`
		}
		if err := json.Unmarshal(raw, &row); err != nil {
			return nil, fmt.Errorf("decode conversion action: %w", err)
		}
		a := row.ConversionAction
		id := int64String(a.ID)
		found[id] = appConversionAction{ID: id, Name: a.Name, Category: a.Category, Status: a.Status, ResourceName: a.ResourceName, Type: a.Type, AppID: a.AppID}
	}
	actions := make([]appConversionAction, 0, len(ids))
	for _, id := range ids {
		action, ok := found[id]
		if !ok {
			action = appConversionAction{ID: id}
		}
		actions = append(actions, action)
	}
	return actions, nil
}

// appConversionTypePrefixes start every conversion action type that measures
// something happening in an app, as opposed to on the web, a call, or a store.
var appConversionTypePrefixes = []string{"GOOGLE_PLAY_", "FIREBASE_", "THIRD_PARTY_APP_ANALYTICS_", "ANDROID_"}

// checkListedConversionActions vets the actions a request names: each has to be
// active and to measure the campaign's own app. Actions already on a campaign
// are not re-checked, since Google accepted them.
func checkListedConversionActions(actions []appConversionAction, appID string) error {
	for _, a := range actions {
		if a.Status == "REMOVED" {
			return fmt.Errorf("conversion action %s is removed — list the active ones with `ads google conversions`", a.label())
		}
		if a.Type != "" && !slices.ContainsFunc(appConversionTypePrefixes, func(prefix string) bool { return strings.HasPrefix(a.Type, prefix) }) {
			return fmt.Errorf("conversion action %s is a %s action, which does not measure an app — list the app's own actions with `ads google conversions`", a.label(), a.Type)
		}
		if a.AppID != "" && appID != "" && a.AppID != appID {
			return fmt.Errorf("conversion action %s belongs to app %s, but the campaign promotes %s", a.label(), a.AppID, appID)
		}
	}
	return nil
}

// checkAppConversionActions applies Google's per-goal rules for
// selective_optimization.conversion_actions, so a list the goal cannot use is
// refused at preview instead of on the confirmed mutate.
func checkAppConversionActions(goal, subType string, actions []appConversionAction) error {
	downloads, inApp := 0, 0
	for _, a := range actions {
		if a.Category == "DOWNLOAD" {
			downloads++
		} else {
			inApp++
		}
	}
	switch {
	case subType == appEngagementSubType && downloads > 0:
		return fmt.Errorf("an App engagement campaign cannot optimize for a download conversion action — list only in-app actions in conversion_actions")
	case downloads > 1:
		return fmt.Errorf("an App campaign takes at most one download conversion action, got %d", downloads)
	case goal == appGoalInstalls && inApp > 0:
		return fmt.Errorf("app_goal %s optimizes only for a download conversion action, but the list holds %d in-app action(s) — pass conversion_actions with just the download action, or set clear_conversion_actions", goal, inApp)
	case goal == appGoalInstallsWithInApp && inApp != 1:
		return fmt.Errorf("app_goal %s needs exactly one in-app conversion action (plus an optional download action), got %d — set conversion_actions", goal, inApp)
	case (goal == appGoalInAppActions || goal == appGoalInAppValue) && inApp == 0:
		return fmt.Errorf("app_goal %s needs at least one in-app conversion action — set conversion_actions (list them with `ads google conversions`)", goal)
	}
	return nil
}

func describeConversionActions(actions []appConversionAction) string {
	if len(actions) == 0 {
		return "none"
	}
	labels := make([]string, len(actions))
	for i, a := range actions {
		labels[i] = a.label()
	}
	return strings.Join(labels, " + ")
}

func conversionActionResourceNames(actions []appConversionAction) []string {
	names := make([]string, len(actions))
	for i, a := range actions {
		names[i] = a.ResourceName
	}
	return names
}

// setAppBiddingFields writes the bidding oneof member for a goal. target is in
// currency units, or a ratio for ROAS; zero for the untargeted strategies.
func setAppBiddingFields(campaign map[string]any, b appBidding, target float64) string {
	switch b.Strategy {
	case "TARGET_CPA":
		campaign["targetCpa"] = map[string]any{"targetCpaMicros": microsString(dollarsToMicros(target))}
		return "targetCpa.targetCpaMicros"
	case "TARGET_ROAS":
		campaign["targetRoas"] = map[string]any{"targetRoas": target}
		return "targetRoas.targetRoas"
	case "MAXIMIZE_CONVERSION_VALUE":
		campaign["maximizeConversionValue"] = map[string]any{}
		return "maximizeConversionValue.targetRoas"
	default:
		campaign["maximizeConversions"] = map[string]any{}
		return "maximizeConversions.targetCpaMicros"
	}
}

// requestedAppTarget returns the target that goal measures out of the three a
// caller can name, and rejects the ones belonging to another goal.
func requestedAppTarget(goal string, targetCPI, targetCPA, targetROAS float64) (float64, error) {
	if targetCPI < 0 || targetCPA < 0 || targetROAS < 0 {
		return 0, fmt.Errorf("targets must be positive")
	}
	values := map[appTargetKind]float64{appTargetCPI: targetCPI, appTargetCPA: targetCPA, appTargetROAS: targetROAS}
	want := appGoalTargetKind(goal)
	for _, kind := range []appTargetKind{appTargetCPI, appTargetCPA, appTargetROAS} {
		if kind != want && values[kind] != 0 {
			return 0, fmt.Errorf("app_goal %s bids toward a %s, not a %s — set app_goal to change what the campaign optimizes for", goal, want, kind)
		}
	}
	return values[want], nil
}

// appUpdatePlan is what an update adds to the campaign operation.
type appUpdatePlan struct {
	changes []string
	mask    []string
}

// planAppBiddingUpdate turns the bidding arguments of update_campaign into the
// campaign fields an App campaign needs, writing them into update. A campaign
// whose goal is not in appBiddings (pre-registration) returns handled=false
// unless the request asks for something only this planner can do.
//
// Omitted means "leave alone" for a target only while it still measures the
// same thing; moving from installs to in-app actions without naming a target
// bids without one, and the preview says so.
func planAppBiddingUpdate(ctx context.Context, c *Client, customerID string, args UpdateCampaignArgs, current campaignBiddingStrategyState, update map[string]any) (plan appUpdatePlan, handled bool, err error) {
	requestsGoalFields := args.AppGoal != "" || len(args.ConversionActions) > 0 || args.ClearConversionActions
	from, known := appBiddingByGoalType(current.AppGoal)
	if !known {
		if requestsGoalFields {
			return plan, false, fmt.Errorf("campaign %s has app bidding goal %q, which app_goal and conversion_actions cannot change — pre-registration campaigns have a fixed goal", args.CampaignID, current.AppGoal)
		}
		return plan, false, nil
	}
	goal, err := parseAppGoal(args.AppGoal)
	if err != nil {
		return plan, false, err
	}
	if goal == "" {
		goal = from.Goal
	}
	kind := appGoalTargetKind(goal)

	// update_campaign has one target_cpa for both cost targets; on an install
	// goal it is the cost per install.
	cpi, cpa := 0.0, args.TargetCPA
	if kind == appTargetCPI {
		cpi, cpa = args.TargetCPA, 0
	}
	target, err := requestedAppTarget(goal, cpi, cpa, args.TargetROAS)
	if err != nil {
		return plan, false, err
	}
	strategy := canonicalBiddingStrategy(args.BiddingStrategy)

	targeted := target != 0
	if target == 0 && kind == appGoalTargetKind(from.Goal) {
		targeted = from.Targeted
	}
	switch strategy {
	case "", "TARGET_CPA", "TARGET_ROAS":
		if strategy != "" && target == 0 {
			return plan, false, fmt.Errorf("%s requires %s", strategy, map[string]string{"TARGET_CPA": "target_cpa (currency units)", "TARGET_ROAS": "target_roas (a ratio, e.g. 3.5)"}[strategy])
		}
	case "MAXIMIZE_CONVERSIONS", "MAXIMIZE_CONVERSION_VALUE":
		if (strategy == "MAXIMIZE_CONVERSION_VALUE") != (kind == appTargetROAS) {
			return plan, false, fmt.Errorf("campaign %s optimizes for %s, which does not bid with %s — pass app_goal to change what it optimizes for", args.CampaignID, goal, strategy)
		}
		// A target alongside MAXIMIZE_* is a targeted App campaign, which
		// Google models as TARGET_CPA / TARGET_ROAS.
		targeted = target != 0
	default:
		return plan, false, fmt.Errorf("an App campaign does not bid with %s — use TARGET_CPA, TARGET_ROAS, MAXIMIZE_CONVERSIONS or MAXIMIZE_CONVERSION_VALUE, or pass app_goal", args.BiddingStrategy)
	}
	if args.ClearTargetCPA || args.ClearTargetROAS {
		if args.ClearTargetROAS != (kind == appTargetROAS) {
			return plan, false, fmt.Errorf("campaign %s optimizes for %s, which has a %s, not the target being cleared", args.CampaignID, goal, kind)
		}
		targeted = false
	}
	to, err := appBiddingFor(goal, targeted)
	if err != nil {
		return plan, false, err
	}
	// A request that names a strategy or a target must agree with the campaign
	// type even when only the value moves.
	if current.SubType == appEngagementSubType {
		if err := checkAppEngagementBidding(to); err != nil {
			return plan, false, err
		}
	}

	goalChanges := to.GoalType != from.GoalType
	strategyChanges := current.Type != to.Strategy
	if to.Targeted && target == 0 && strategyChanges && (goalChanges || strategy != "") {
		return plan, false, fmt.Errorf("campaign %s needs a %s to bid with %s — pass the target", args.CampaignID, kind, to.Strategy)
	}
	explicit := strategy != "" || args.ClearTargetCPA || args.ClearTargetROAS
	writeBidding := target != 0 || (!to.Targeted && (goalChanges || (explicit && strategyChanges)))
	if writeBidding {
		plan.mask = append(plan.mask, setAppBiddingFields(update, to, target))
	}
	if goalChanges {
		update["appCampaignSetting"] = map[string]any{"biddingStrategyGoalType": to.GoalType}
		plan.mask = append(plan.mask, "appCampaignSetting.biddingStrategyGoalType")
	}
	if goalChanges || writeBidding {
		plan.changes = append(plan.changes, fmt.Sprintf("app bidding %s → %s",
			describeAppBidding(from, current.target(from)), describeAppBidding(to, pickTarget(target, current.target(to)))))
	}

	actionsRequested := len(args.ConversionActions) > 0 || args.ClearConversionActions
	// The list is checked when it changes or when the goal it serves does.
	if !actionsRequested && to.Goal == from.Goal {
		return plan, true, nil
	}
	currentIDs, err := parseConversionActionRefs(current.ConversionActions)
	if err != nil {
		return plan, false, fmt.Errorf("read the conversion actions of campaign %s: %w", args.CampaignID, err)
	}
	nextIDs := currentIDs
	if args.ClearConversionActions {
		nextIDs = nil
	} else if len(args.ConversionActions) > 0 {
		if nextIDs, err = parseConversionActionRefs(args.ConversionActions); err != nil {
			return plan, false, err
		}
	}
	all := slices.Clone(currentIDs)
	for _, id := range nextIDs {
		if !slices.Contains(all, id) {
			all = append(all, id)
		}
	}
	resolved, err := fetchAppConversionActions(ctx, c, customerID, all)
	if err != nil {
		return plan, false, err
	}
	pick := func(ids []string) []appConversionAction {
		out := make([]appConversionAction, 0, len(ids))
		for _, id := range ids {
			out = append(out, resolved[slices.Index(all, id)])
		}
		return out
	}
	// Actions being dropped only appear in the preview, so they may be missing.
	before, after := pick(currentIDs), pick(nextIDs)
	if err := requireConversionActions(after, customerID); err != nil {
		return plan, false, err
	}
	if len(args.ConversionActions) > 0 {
		if err := checkListedConversionActions(after, current.AppID); err != nil {
			return plan, false, err
		}
	}
	if err := checkAppConversionActions(to.Goal, current.SubType, after); err != nil {
		return plan, false, err
	}
	if actionsRequested {
		if len(after) > 0 {
			update["selectiveOptimization"] = map[string]any{"conversionActions": conversionActionResourceNames(after)}
		}
		// Masked and left unset, the list is cleared.
		plan.mask = append(plan.mask, "selectiveOptimization.conversionActions")
		plan.changes = append(plan.changes, fmt.Sprintf("conversion actions %s → %s", describeConversionActions(before), describeConversionActions(after)))
	}
	return plan, true, nil
}

func pickTarget(requested, current float64) float64 {
	if requested != 0 {
		return requested
	}
	return current
}

func describeAppBidding(b appBidding, target float64) string {
	switch {
	case !b.Targeted:
		return b.Goal + " without a " + appGoalTargetKind(b.Goal).String()
	case target == 0:
		return b.Goal + " with a " + appGoalTargetKind(b.Goal).String()
	default:
		return fmt.Sprintf("%s with %s %g", b.Goal, appGoalTargetKind(b.Goal), target)
	}
}
