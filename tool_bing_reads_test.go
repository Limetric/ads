package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"
)

// bingCapture serves one JSON body and records the last request to route.
func bingCapture(t *testing.T, route, response string) (*httptest.Server, *map[string]any) {
	t.Helper()
	got := map[string]any{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != route {
			t.Errorf("request = %s %s, want POST %s", r.Method, r.URL.Path, route)
		}
		clear(got)
		if err := json.NewDecoder(r.Body).Decode(&got); err != nil {
			t.Errorf("decode request: %v", err)
		}
		_, _ = w.Write([]byte(response))
	}))
	t.Cleanup(srv.Close)
	return srv, &got
}

func assertBingBody(t *testing.T, got map[string]any, want string) {
	t.Helper()
	var expected map[string]any
	if err := json.Unmarshal([]byte(want), &expected); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, expected) {
		encoded, _ := json.Marshal(got)
		t.Errorf("request body = %s\nwant %s", encoded, want)
	}
}

func TestRunBingAds(t *testing.T) {
	srv, got := bingCapture(t, "/CampaignManagement/v13/Ads/QueryByAdGroupId", `{"Ads":[
		{"Id":"1","Type":"ResponsiveSearch","Status":"Active","EditorialStatus":"Active","Path1":"sale","FinalUrls":["https://example.com"],
		 "Headlines":[{"Asset":{"Id":"5","Type":"TextAsset","Text":"Run fast"},"PinnedField":"Headline1"},{"Asset":{"Text":"Free returns"},"PinnedField":null}],
		 "Descriptions":[{"Asset":{"Text":"Shop now"}}]},
		{"Id":"2","Type":"ExpandedText","Status":"Paused","TitlePart1":"One","TitlePart2":"Two","TitlePart3":"","Text":"Body","TextPart2":"More"},
		{"Id":"3","Type":"ResponsiveAd","Headline":"Look","LongHeadline":{"Asset":{"Text":"Look here"}},"Descriptions":[{"Asset":{"Text":"Here"}}],"Headlines":null},
		{"Id":"4","Type":"ResponsiveAd","LongHeadline":{"Asset":{"Text":"L1"}},"LongHeadlines":[{"Asset":{"Text":"L1"}},{"Asset":{"Text":"L2"}}]}]}`)
	res, err := runBingAds(t.Context(), newTestBingClient(t, srv), BingAdsArgs{AdGroupID: "11"})
	if err != nil {
		t.Fatal(err)
	}
	assertBingBody(t, *got, `{"AdGroupId":"11","AdTypes":["Text","Product","AppInstall","ExpandedText","DynamicSearch","ResponsiveAd","ResponsiveSearch","Hotel"],"ReturnAdditionalFields":"LongHeadlines"}`)
	want := []BingAdRow{
		{AdID: "1", AdType: "ResponsiveSearch", Status: "Active", EditorialStatus: "Active", Path1: "sale", FinalURLs: []string{"https://example.com"},
			Headlines: []BingAdText{{"Run fast", "Headline1"}, {"Free returns", ""}}, Descriptions: []BingAdText{{"Shop now", ""}}},
		{AdID: "2", AdType: "ExpandedText", Status: "Paused", Headlines: []BingAdText{{"One", ""}, {"Two", ""}}, Descriptions: []BingAdText{{"Body", ""}, {"More", ""}}},
		{AdID: "3", AdType: "ResponsiveAd", Headlines: []BingAdText{{"Look", ""}}, LongHeadlines: []BingAdText{{"Look here", ""}}, Descriptions: []BingAdText{{"Here", ""}}},
		{AdID: "4", AdType: "ResponsiveAd", LongHeadlines: []BingAdText{{"L1", ""}, {"L2", ""}}},
	}
	if res.TotalCount != 4 || !reflect.DeepEqual(res.Ads, want) {
		t.Errorf("result = %+v\nwant %+v", res.Ads, want)
	}
	if _, err := runBingAds(t.Context(), newTestBingClient(t, srv), BingAdsArgs{}); err == nil {
		t.Error("an ad group ID is required")
	}
}

func TestRunBingNegativeKeywords(t *testing.T) {
	const route = "/CampaignManagement/v13/NegativeKeywords/QueryByEntityIds"
	const response = `{"EntityNegativeKeywords":[{"EntityId":"1","EntityType":"Campaign","NegativeKeywords":[{"Id":"9","Text":"free","MatchType":"Phrase"}]}],"PartialErrors":[]}`
	for name, tc := range map[string]struct {
		args        BingNegativeKeywordsArgs
		body, level string
	}{
		"campaign": {BingNegativeKeywordsArgs{CampaignID: "1"}, `{"EntityType":"Campaign","EntityIds":["1"]}`, "Campaign"},
		"ad group": {BingNegativeKeywordsArgs{CampaignID: "1", AdGroupID: "11"}, `{"EntityType":"AdGroup","EntityIds":["11"],"ParentEntityId":"1"}`, "AdGroup"},
	} {
		t.Run(name, func(t *testing.T) {
			srv, got := bingCapture(t, route, response)
			res, err := runBingNegativeKeywords(t.Context(), newTestBingClient(t, srv), tc.args)
			if err != nil {
				t.Fatal(err)
			}
			assertBingBody(t, *got, tc.body)
			want := []BingNegativeKeywordRow{{"9", "free", "Phrase"}}
			if res.Level != tc.level || res.TotalCount != 1 || !reflect.DeepEqual(res.NegativeKeywords, want) {
				t.Errorf("result = %+v", res)
			}
		})
	}

	// "Could not read" must not look like "has no negatives".
	srv, _ := bingCapture(t, route, `{"EntityNegativeKeywords":[null],"PartialErrors":[{"Code":1100,"ErrorCode":"InvalidCampaignId","Index":0}]}`)
	_, err := runBingNegativeKeywords(t.Context(), newTestBingClient(t, srv), BingNegativeKeywordsArgs{CampaignID: "1"})
	if err == nil || !strings.Contains(err.Error(), "InvalidCampaignId") {
		t.Errorf("a partial error must fail the read: %v", err)
	}
	for _, args := range []BingNegativeKeywordsArgs{{AdGroupID: "11"}, {CampaignID: "1", AdGroupID: "x"}} {
		if _, err := runBingNegativeKeywords(t.Context(), newTestBingClient(t, srv), args); err == nil {
			t.Errorf("args %+v must be rejected", args)
		}
	}
}

func TestRunBingKeywordIdeas(t *testing.T) {
	const route = "/AdInsight/v13/KeywordIdeas/Query"
	srv, got := bingCapture(t, route, `{"KeywordIdeas":[
		{"Keyword":"weak","Source":"SuggestionFromKeyword","Relevance":0.1,"MonthlySearchCounts":null},
		{"Keyword":"strong","Source":"SuggestionFromKeyword","Relevance":0.9,"Competition":"High","SuggestedBid":1.5,"MonthlySearchCounts":["300","100"]},
		{"Keyword":"shoes","Source":"Seed","Relevance":0.2,"MonthlySearchCounts":["10"]}]}`)
	c := newTestBingClient(t, srv)
	res, err := runBingKeywordIdeas(t.Context(), c, BingKeywordIdeasArgs{
		SeedKeywords: []string{"shoes", " "}, URL: "https://example.com", LocationIDs: []string{"190"}, Language: "german", Limit: 2,
	})
	if err != nil {
		t.Fatal(err)
	}
	assertBingBody(t, *got, `{"ExpandIdeas":true,
		"IdeaAttributes":["Keyword","Source","MonthlySearchCounts","SuggestedBid","Competition","Relevance"],
		"SearchParameters":[
			{"Type":"LanguageSearchParameter","Languages":[{"Type":"LanguageCriterion","Language":"German"}]},
			{"Type":"LocationSearchParameter","Locations":[{"Type":"LocationCriterion","LocationId":"190"}]},
			{"Type":"NetworkSearchParameter","Network":{"Type":"NetworkCriterion","Network":"OwnedAndOperatedAndSyndicatedSearch"}},
			{"Type":"QuerySearchParameter","Queries":["shoes"]},
			{"Type":"UrlSearchParameter","Url":"https://example.com"}]}`)
	// The seed leads, then relevance decides; the limit drops the weakest.
	if len(res.KeywordIdeas) != 2 || res.KeywordIdeas[0].Keyword != "shoes" || res.KeywordIdeas[1].Keyword != "strong" {
		t.Fatalf("ideas = %+v", res.KeywordIdeas)
	}
	if avg := res.KeywordIdeas[1].AvgMonthlySearches; avg == nil || *avg != 200 {
		t.Errorf("average = %v, want 200", avg)
	}
	if res.TotalCount != 3 || !strings.Contains(res.Message, "2 of 3") {
		t.Errorf("a cut-off list must say so: %+v", res)
	}

	// A keyword with no volume data has no average, rather than an average of 0.
	all, err := runBingKeywordIdeas(t.Context(), c, BingKeywordIdeasArgs{SeedKeywords: []string{"shoes"}, LocationIDs: []string{"190"}})
	if err != nil {
		t.Fatal(err)
	}
	if weak := all.KeywordIdeas[2]; weak.Keyword != "weak" || weak.AvgMonthlySearches != nil || all.Message != "" {
		t.Errorf("result = %+v", all)
	}
}

func TestRunBingKeywordIdeas_RejectsBadInput(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		t.Error("invalid input must not reach the API")
	}))
	defer srv.Close()
	c := newTestBingClient(t, srv)
	us, seed := []string{"190"}, []string{"shoes"}
	for name, args := range map[string]BingKeywordIdeasArgs{
		"no seed or url": {LocationIDs: us},
		"no location":    {SeedKeywords: seed},
		"bad location":   {SeedKeywords: seed, LocationIDs: []string{"US"}},
		"too many seeds": {SeedKeywords: strings.Split(strings.Repeat("a,", 201), ","), LocationIDs: us},
		"negative limit": {SeedKeywords: seed, LocationIDs: us, Limit: -1},
	} {
		if _, err := runBingKeywordIdeas(t.Context(), c, args); err == nil {
			t.Errorf("%s must be rejected", name)
		}
	}
}

func TestCLI_BingReads(t *testing.T) {
	useTempState(t)
	clearBingEnv(t)
	srv := bingJSONServer(t, map[string]string{
		"/Ads/QueryByAdGroupId":              `{"Ads":[{"Id":"1","Type":"Text","Title":"Hello"}]}`,
		"/NegativeKeywords/QueryByEntityIds": `{"EntityNegativeKeywords":[{"NegativeKeywords":[{"Id":"9","Text":"free"}]}]}`,
		"/KeywordIdeas/Query":                `{"KeywordIdeas":[{"Keyword":"trainers","SuggestedBid":1.25,"MonthlySearchCounts":["40"]}]}`,
	})
	defer srv.Close()
	t.Setenv("BING_ADS_API_BASE_URL", srv.URL)
	t.Setenv("BING_ADS_ACCOUNT_ID", "123456")
	for _, tc := range []struct {
		args []string
		want []string
	}{
		{[]string{"bing", "ads", "--ad-group-id", "11"}, []string{"Hello"}},
		{[]string{"bing", "negative-keywords", "--campaign-id", "1"}, []string{"free"}},
		{[]string{"bing", "keyword-ideas", "--seed", "shoes", "--location-id", "190", "--format", "csv"}, []string{"avg_monthly_searches", "trainers", "40", "1.25"}},
	} {
		out, err := runCLI(t, tc.args...)
		if err != nil {
			t.Fatalf("%v: %v\n%s", tc.args, err, out)
		}
		for _, want := range tc.want {
			if !strings.Contains(out, want) {
				t.Errorf("%v: output missing %q:\n%s", tc.args, want, out)
			}
		}
	}
}

func TestRunBingSearchTerms(t *testing.T) {
	useTempState(t)
	bingReportPollInterval = time.Millisecond
	t.Cleanup(func() { bingReportPollInterval = 2 * time.Second })
	srv := bingReportServer(t, 0, "SearchQuery,Clicks\nred shoes,7\n")
	defer srv.Close()
	res, err := runBingSearchTerms(t.Context(), newTestBingClient(t, srv), BingPerformanceArgs{})
	if err != nil {
		t.Fatal(err)
	}
	if res.RowCount != 1 || !strings.Contains(string(res.Rows[0]), "red shoes") {
		t.Errorf("result = %+v", res)
	}
	spec := bingReportSpec{Preset: bingSearchTermsPreset, AccountID: "123456"}
	body, err := spec.requestBody()
	if err != nil {
		t.Fatal(err)
	}
	if kind := body["ReportRequest"].(map[string]any)["Type"]; kind != "SearchQueryPerformanceReportRequest" {
		t.Errorf("report type = %v", kind)
	}
}
