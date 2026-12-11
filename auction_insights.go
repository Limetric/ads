package main

import (
	"bufio"
	"encoding/csv"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/spf13/cobra"
)

type auctionInsightsExport struct {
	Preamble [][]string          `json:"preamble,omitempty"`
	Columns  []string            `json:"columns"`
	RowCount int                 `json:"row_count"`
	Rows     []map[string]string `json:"rows"`
}

func readAuctionInsightsCSV(input io.Reader) (auctionInsightsExport, error) {
	buffered := bufio.NewReader(input)
	peek, _ := buffered.Peek(3)
	prefix := string(peek)
	switch {
	case prefix == "\ufeff":
		_, _ = buffered.Discard(3)
	case strings.HasPrefix(prefix, "\xff\xfe"), strings.HasPrefix(prefix, "\xfe\xff"):
		return auctionInsightsExport{}, fmt.Errorf("UTF-16 CSV export. Choose the plain .csv download option in Google Ads")
	}
	r := csv.NewReader(buffered)
	r.FieldsPerRecord = -1 // Google can put the report title and date range above the header.
	result := auctionInsightsExport{Rows: make([]map[string]string, 0)}
	for result.Columns == nil {
		record, err := r.Read()
		if err == io.EOF {
			return auctionInsightsExport{}, fmt.Errorf("missing Display URL domain or Shop display name column. Download the English Auction Insights report using the plain .csv option in Google Ads")
		}
		if err != nil {
			return auctionInsightsExport{}, fmt.Errorf("read CSV header: %w", err)
		}
		for _, column := range record {
			label := strings.ToLower(strings.TrimSpace(column))
			if label == "display url domain" || label == "shop display name" {
				result.Columns = record
				break
			}
		}
		if result.Columns == nil {
			result.Preamble = append(result.Preamble, record)
		}
	}

	seen := make(map[string]bool, len(result.Columns))
	for _, column := range result.Columns {
		if strings.TrimSpace(column) == "" {
			return auctionInsightsExport{}, fmt.Errorf("CSV header contains an empty column name")
		}
		if seen[column] {
			return auctionInsightsExport{}, fmt.Errorf("CSV header repeats column %q", column)
		}
		seen[column] = true
	}

	r.FieldsPerRecord = len(result.Columns)
	for {
		record, err := r.Read()
		if err == io.EOF {
			break
		}
		if err != nil {
			return auctionInsightsExport{}, fmt.Errorf("read CSV row: %w", err)
		}
		row := make(map[string]string, len(record))
		for i, value := range record {
			row[result.Columns[i]] = value
		}
		result.Rows = append(result.Rows, row)
	}
	result.RowCount = len(result.Rows)
	return result, nil
}

var auctionInsightsCmd = &cobra.Command{
	Use:   "auction-insights <csv-file|->",
	Short: "Read a Google Ads Auction Insights CSV export as JSON",
	Long:  "Download the English Auction Insights report using the plain .csv option in Google Ads. Pass its path or use - to read CSV from stdin.",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		path := args[0]
		input := cmd.InOrStdin()
		if path != "-" {
			file, err := os.Open(path)
			if err != nil {
				return fmt.Errorf("open Auction Insights CSV: %w", err)
			}
			defer file.Close()
			input = file
		}
		result, err := readAuctionInsightsCSV(input)
		if err != nil {
			return fmt.Errorf("read Auction Insights CSV %q: %w", path, err)
		}
		return printJSON(cmd.OutOrStdout(), result)
	},
}
