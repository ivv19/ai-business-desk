package model

import (
	"bytes"
	"encoding/json"
	"io"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

type Intent string

const (
	IntentPrice           Intent = "price"
	IntentServiceQuestion Intent = "service_question"
	IntentAvailability    Intent = "availability"
	IntentBook            Intent = "book"
	IntentReschedule      Intent = "reschedule"
	IntentCancel          Intent = "cancel"
	IntentRawFiles        Intent = "raw_files"
	IntentCameraAnxiety   Intent = "camera_anxiety"
	IntentPhotoOutcome    Intent = "photo_outcome"
	IntentRetouching      Intent = "retouching"
	IntentProductPhoto    Intent = "product_photo"
	IntentHumanHandoff    Intent = "human_handoff"
	IntentUnknown         Intent = "unknown"
)

type Topic struct {
	Intent   Intent `json:"intent"`
	Evidence string `json:"evidence"`
}

// Extraction consists of read-only hints. Evidence and captured fields come
// directly from the excerpt and do not confer authorization or confirm facts.
type Extraction struct {
	Topics        []Topic `json:"topics"`
	Service       *string `json:"service"`
	RequestedDate *string `json:"requested_date"`
	RequestedTime *string `json:"requested_time"`
}

func (x Extraction) Has(intent Intent) bool {
	return slices.ContainsFunc(x.Topics, func(topic Topic) bool { return topic.Intent == intent })
}

var intents = []Intent{
	IntentPrice, IntentServiceQuestion, IntentAvailability, IntentBook,
	IntentReschedule, IntentCancel, IntentRawFiles, IntentHumanHandoff, IntentUnknown,
	IntentCameraAnxiety, IntentPhotoOutcome, IntentRetouching, IntentProductPhoto,
}

var extractionKeys = []string{"topics", "service", "requested_date", "requested_time"}
var topicKeys = []string{"intent", "evidence"}

func closedObject(keys []string, properties map[string]any) map[string]any {
	return map[string]any{
		"type": "object", "additionalProperties": false, "required": keys, "properties": properties,
	}
}

// Use OpenAI's strict subset. Local validation enforces direct quotation,
// duplicate-key rejection, and semantic bounds independently of the vendor.
var extractionSchema = closedObject(extractionKeys, map[string]any{
	"topics": map[string]any{
		"type": "array", "items": closedObject(topicKeys, map[string]any{
			"intent":   map[string]any{"type": "string", "enum": intents},
			"evidence": map[string]any{"type": "string"},
		}),
	},
	"service":        map[string]any{"type": []string{"string", "null"}},
	"requested_date": map[string]any{"type": []string{"string", "null"}},
	"requested_time": map[string]any{"type": []string{"string", "null"}},
})

func parseExtraction(data, inquiry string) (Extraction, error) {
	var result Extraction
	fields, err := exactObject([]byte(data), extractionKeys)
	if err != nil {
		return result, err
	}
	var topics []json.RawMessage
	if json.Unmarshal(fields["topics"], &topics) != nil || len(topics) == 0 || len(topics) > len(intents)-1 {
		return Extraction{}, ErrInvalidOutput
	}
	for _, raw := range topics {
		topic, err := parseTopic(raw, inquiry)
		if err != nil || result.Has(topic.Intent) {
			return Extraction{}, ErrInvalidOutput
		}
		result.Topics = append(result.Topics, topic)
	}
	for _, field := range []struct {
		name   string
		value  **string
		length int
	}{
		{"service", &result.Service, 100},
		{"requested_date", &result.RequestedDate, 60},
		{"requested_time", &result.RequestedTime, 60},
	} {
		if json.Unmarshal(fields[field.name], field.value) != nil ||
			(*field.value != nil && !validExcerpt(**field.value, inquiry, field.length)) {
			return Extraction{}, ErrInvalidOutput
		}
	}
	if result.Has(IntentUnknown) {
		if len(result.Topics) != 1 || result.Service != nil || result.RequestedDate != nil || result.RequestedTime != nil {
			return Extraction{}, ErrInvalidOutput
		}
		return Extraction{}, ErrUnknown
	}
	return result, nil
}

func parseTopic(raw []byte, inquiry string) (Topic, error) {
	var topic Topic
	fields, err := exactObject(raw, topicKeys)
	if err != nil {
		return topic, err
	}
	var evidence *string
	if json.Unmarshal(fields["intent"], &topic.Intent) != nil || !slices.Contains(intents, topic.Intent) ||
		json.Unmarshal(fields["evidence"], &evidence) != nil || evidence == nil {
		return Topic{}, ErrInvalidOutput
	}
	if topic.Intent == IntentUnknown {
		if *evidence != "" {
			return Topic{}, ErrInvalidOutput
		}
	} else if !validExcerpt(*evidence, inquiry, 200) {
		return Topic{}, ErrInvalidOutput
	}
	topic.Evidence = *evidence
	return topic, nil
}

func validExcerpt(value, inquiry string, maxRunes int) bool {
	return value != "" && value == strings.TrimSpace(value) && utf8.RuneCountInString(value) <= maxRunes &&
		strings.IndexFunc(value, unicode.IsControl) < 0 && strings.Contains(inquiry, value)
}

func exactObject(raw []byte, keys []string) (map[string]json.RawMessage, error) {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	start, err := decoder.Token()
	if err != nil || start != json.Delim('{') {
		return nil, ErrInvalidOutput
	}
	fields := make(map[string]json.RawMessage, len(keys))
	for decoder.More() {
		token, err := decoder.Token()
		name, isString := token.(string)
		if err != nil || !isString || !slices.Contains(keys, name) || fields[name] != nil {
			return nil, ErrInvalidOutput
		}
		var value json.RawMessage
		if decoder.Decode(&value) != nil {
			return nil, ErrInvalidOutput
		}
		fields[name] = value
	}
	end, err := decoder.Token()
	var extra json.RawMessage
	if err != nil || end != json.Delim('}') || len(fields) != len(keys) || decoder.Decode(&extra) != io.EOF {
		return nil, ErrInvalidOutput
	}
	return fields, nil
}
