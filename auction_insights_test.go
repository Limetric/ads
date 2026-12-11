package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestCLI_AuctionInsights(t *testing.T) {
	const export = "\ufeff\"Auction insights report\"\r\nNovember 1 - 30, 2026\r\n" +
		"Day,Display URL domain,Impression share,Overlap rate\r\n" +
		"2026-11-01,You,14.20%,--\r\n2026-11-01,example.com,< 10%,21.00%\r\n"
	path := filepath.Join(t.TempDir(), "Auction insights.csv")
	if err := os.WriteFile(path, []byte(export), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, input := range []struct{ name, path string }{{"file", path}, {"stdin", "-"}} {
		t.Run(input.name, func(t *testing.T) {
			if input.path == "-" {
				rootCmd.SetIn(strings.NewReader(export))
				t.Cleanup(func() { rootCmd.SetIn(nil) })
			}
			out, err := runCLI(t, "google", "auction-insights", input.path)
			if err != nil {
				t.Fatal(err)
			}
			var got auctionInsightsExport
			if err := json.Unmarshal([]byte(out), &got); err != nil {
				t.Fatal(err)
			}
			want := auctionInsightsExport{
				Preamble: [][]string{{"Auction insights report"}, {"November 1 - 30", " 2026"}},
				Columns:  []string{"Day", "Display URL domain", "Impression share", "Overlap rate"},
				RowCount: 2,
				Rows: []map[string]string{
					{"Day": "2026-11-01", "Display URL domain": "You", "Impression share": "14.20%", "Overlap rate": "--"},
					{"Day": "2026-11-01", "Display URL domain": "example.com", "Impression share": "< 10%", "Overlap rate": "21.00%"},
				},
			}
			if !reflect.DeepEqual(got, want) {
				t.Errorf("parsed export = %#v, want %#v", got, want)
			}
		})
	}
}

func TestReadAuctionInsightsCSV(t *testing.T) {
	for _, tc := range []struct {
		name, csv, wantErr string
	}{
		{"header only", "Display URL domain,Impression share\n", ""},
		{"wrong report", "Campaign,Impressions\nExample,100\n", "missing Display URL domain"},
		{"UTF-16LE Excel export", "\xff\xfeD\x00", "Choose the plain .csv download option"},
		{"UTF-16BE export", "\xfe\xff\x00D", "Choose the plain .csv download option"},
		{"duplicate column", "Display URL domain,Impression share,Impression share\n", "repeats column"},
		{"truncated row", "Display URL domain,Impression share\nexample.com\n", "wrong number of fields"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := readAuctionInsightsCSV(strings.NewReader(tc.csv))
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("readAuctionInsightsCSV error = %v, want %q", err, tc.wantErr)
				}
				return
			}
			if err != nil || got.Rows == nil || len(got.Rows) != 0 || got.RowCount != 0 {
				t.Fatalf("expected an empty report, got %#v, %v", got, err)
			}
		})
	}
}

func TestReadAuctionInsightsCSV_Shopping(t *testing.T) {
	input := "Shopping Auction Insights\nWeek,Shop display name,Shopping overlap rate\n2026-11-02,\"Example, Inc.\",21.00%\n"
	got, err := readAuctionInsightsCSV(strings.NewReader(input))
	if err != nil {
		t.Fatal(err)
	}
	want := auctionInsightsExport{
		Preamble: [][]string{{"Shopping Auction Insights"}},
		Columns:  []string{"Week", "Shop display name", "Shopping overlap rate"},
		RowCount: 1,
		Rows:     []map[string]string{{"Week": "2026-11-02", "Shop display name": "Example, Inc.", "Shopping overlap rate": "21.00%"}},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("parsed Shopping export = %#v, want %#v", got, want)
	}
}
