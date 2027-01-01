//go:build unix

package main

import (
	"encoding/json"
	"fmt"
	"net/url"
	"sort"
)

// runCost fetches and prints the estimated monthly cost of the current
// inventory. Flags: --json (raw), --home <dir>.
func runCost(args []string) error {
	fs, home := newVerbFlags(cmdCost, "Estimate the monthly cost of the current resources.")
	jsonOut := fs.Bool("json", false, "print the answer of the server as JSON")

	if err := parseVerbFlags(fs, args); err != nil {
		return ignoreHelp(err)
	}

	dir, err := runDir(*home)
	if err != nil {
		return err
	}

	api, err := newAdminAPI(dir)
	if err != nil {
		return err
	}

	body, err := netGET(api, "cost", url.Values{})
	if err != nil {
		return err
	}

	if *jsonOut {
		fmt.Println(string(body))

		return nil
	}

	return printCost(body)
}

func printCost(body []byte) error {
	var resp struct {
		EstimatedMonthlyUSD float64            `json:"estimatedMonthlyUsd"`
		ByService           map[string]float64 `json:"byService"`
		Resources           []struct {
			Provider string `json:"provider"`
		} `json:"resources"`
	}

	if err := json.Unmarshal(body, &resp); err != nil {
		return err
	}

	if len(resp.ByService) == 0 {
		fmt.Println("nothing to estimate: no always-on resources and no stored objects (requests and other usage are not priced)")

		return nil
	}

	keys := make([]string, 0, len(resp.ByService))
	for k := range resp.ByService {
		keys = append(keys, k)
	}

	sort.Strings(keys)

	fmt.Printf("%-24s %12s\n", "PROVIDER/SERVICE", "EST. MONTHLY")

	for _, k := range keys {
		fmt.Printf("%-24s %11s%.2f\n", k, "$", resp.ByService[k])
	}

	fmt.Printf("%-24s %11s%.2f\n", "TOTAL", "$", resp.EstimatedMonthlyUSD)
	fmt.Println("note: rough estimate of always-on resources and stored objects; requests, DB throughput and data transfer are excluded")

	return nil
}
