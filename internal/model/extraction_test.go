package model

import (
	"errors"
	"strings"
	"testing"
)

func TestSchemaRejectsUnsupportedFieldsAndUnevidencedClaims(t *testing.T) {
	for _, tc := range []struct{ name, data string }{
		{"empty", ""},
		{"null top level", `null`},
		{"fenced", "```json\n" + resultExample + "\n```"},
		{"trailing object", resultExample + `{}`},
		{"missing required", strings.Replace(resultExample, `,"requested_time":"下午三点"`, "", 1)},
		{"invented tool", strings.Replace(resultExample, `"topics":`, `"action":"book_now","topics":`, 1)},
		{"wrong case", strings.Replace(resultExample, `"topics"`, `"Topics"`, 1)},
		{"duplicate top key", strings.Replace(resultExample, `"service":`, `"service":null,"service":`, 1)},
		{"unsupported topics", strings.Replace(resultExample, `"availability"`, `"confirmed"`, 1)},
		{"duplicate topics", strings.Replace(resultExample, `"price"`, `"availability"`, 1)},
		{"duplicate inner key", strings.Replace(resultExample, `"evidence":`, `"evidence":"empty","evidence":`, 1)},
		{"null evidence", strings.Replace(resultExample, `"有空吗"`, `null`, 1)},
		{"invented evidence", strings.Replace(resultExample, `"有空吗"`, `"空闲档期"`, 1)},
		{"normalized time", strings.Replace(resultExample, `"下午三点"`, `"15:00"`, 1)},
		{"unknown claimed with evidence", strings.Replace(unknownResult, `"evidence":""`, `"evidence":"周六"`, 1)},
		{"unknown with a filled field", strings.Replace(unknownResult, `"service":null`, `"service":"外景写真"`, 1)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			result, err := parseExtraction(tc.data, inquiryExample)
			if len(result.Topics) != 0 || !errors.Is(err, ErrInvalidOutput) {
				t.Fatalf("unexpected output: %+v %v", result, err)
			}
		})
	}
}
