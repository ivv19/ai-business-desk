package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"

	"pet-grooming-agent/internal/intake"
)

type replayCase struct {
	ID       string       `json:"id"`
	Input    intake.Input `json:"input"`
	Expected struct {
		Route         string   `json:"route"`
		MissingFields []string `json:"missing_fields"`
	} `json:"expected"`
}

func replay(reader io.Reader, output io.Writer) error {
	d := json.NewDecoder(reader)
	d.DisallowUnknownFields()
	var cases []replayCase
	if err := d.Decode(&cases); err != nil {
		return errors.New("invalid case file: check input and expected fields")
	}
	if len(cases) == 0 || d.Decode(new(any)) != io.EOF {
		return errors.New("provide exactly one nonempty case array")
	}
	seen := make(map[string]bool, len(cases))
	failed := 0
	for _, c := range cases {
		if c.ID == "" || seen[c.ID] || c.Expected.Route == "" ||
			strings.ContainsFunc(c.ID, func(r rune) bool {
				return !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '-')
			}) {
			return errors.New("each case needs a distinct alphanumeric identifier and an expected route")
		}
		seen[c.ID] = true
		decision := intake.Suggest(c.Input)
		if decision.Route != c.Expected.Route || !slices.Equal(decision.MissingFields, c.Expected.MissingFields) {
			failed++
			fmt.Fprintf(output, "FAIL %s: got route %s, missing fields %v\n", c.ID, decision.Route, decision.MissingFields)
		}
	}
	fmt.Fprintf(output, "%s: %d/%d passed\n", intake.PolicyVersion, len(cases)-failed, len(cases))
	if failed > 0 {
		return errors.New("intake replay failed")
	}
	return nil
}

func run(args []string, output io.Writer) error {
	path := "evals/intake-cases.json"
	switch len(args) {
	case 0:
	case 1:
		path = args[0]
	default:
		return errors.New("usage: intake-replay [case-file.json]")
	}
	file, err := os.Open(path)
	if err != nil {
		return err
	}
	defer file.Close()
	const maxSize = 256 * 1024
	stat, err := file.Stat()
	if err != nil {
		return err
	}
	if !stat.Mode().IsRegular() || stat.Size() > maxSize {
		return errors.New("case file must be a regular file, at most 256 KiB")
	}
	return replay(io.LimitReader(file, maxSize), output)
}

func main() {
	if err := run(os.Args[1:], os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
