package workflow

import (
	"bytes"
	"encoding/json"
	"io"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

var idPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.:-]{0,95}$`)

type Session struct {
	TenantID string
	ActorID  string
}

type Event struct {
	EventID  string          `json:"eventId"`
	TenantID string          `json:"tenantId"`
	ActorID  string          `json:"actorId"`
	Type     string          `json:"type"`
	Data     json.RawMessage `json:"data"`
}

type Extraction struct {
	SchemaVersion      string  `json:"schemaVersion"`
	Intent             string  `json:"intent"`
	ServiceCode        *string `json:"serviceCode"`
	RequestedDate      *string `json:"requestedDate"`
	TimePreference     *string `json:"timePreference"`
	RequestedStartTime *string `json:"requestedStartTime"`
	PetName            *string `json:"petName"`
	PetSpecies         *string `json:"petSpecies"`
	PetSize            *string `json:"petSize"`
	EscalationReason   *string `json:"escalationReason"`
}

type command struct {
	intakeID, offerID, slotID, bookingID string
	accepted, consent                    bool
	extract                              Extraction
}

var commandFields = map[string][]string{
	"intake":   {"intentExtract"},
	"query":    {"intakeId"},
	"offer":    {"intakeId", "slotId"},
	"confirm":  {"offerId", "accepted"},
	"cancel":   {"bookingId", "accepted"},
	"waitlist": {"intakeId", "slotId", "consent"},
	"complete": {"bookingId"},
}

func exactObject(raw json.RawMessage, names []string) (map[string]json.RawMessage, bool) {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	if token, err := decoder.Token(); err != nil || token != json.Delim('{') {
		return nil, false
	}
	fields := make(map[string]json.RawMessage, len(names))
	for decoder.More() {
		key, err := decoder.Token()
		name, ok := key.(string)
		if err != nil || !ok || !slices.Contains(names, name) {
			return nil, false
		}
		if _, duplicate := fields[name]; duplicate {
			return nil, false
		}
		var value json.RawMessage
		if decoder.Decode(&value) != nil {
			return nil, false
		}
		fields[name] = value
	}
	var trailing json.RawMessage
	if token, err := decoder.Token(); err != nil || token != json.Delim('}') || len(fields) != len(names) || decoder.Decode(&trailing) != io.EOF {
		return nil, false
	}
	return fields, true
}

func parseCommand(kind string, raw json.RawMessage) (command, bool) {
	names, known := commandFields[kind]
	fields, valid := exactObject(raw, names)
	if !known || !valid {
		return command{}, false
	}
	var parsed command
	for key, target := range map[string]*string{
		"intakeId": &parsed.intakeID, "slotId": &parsed.slotID,
		"offerId": &parsed.offerID, "bookingId": &parsed.bookingID,
	} {
		if raw, exists := fields[key]; exists && (json.Unmarshal(raw, target) != nil || !idPattern.MatchString(*target)) {
			return command{}, false
		}
	}
	for key, target := range map[string]*bool{"accepted": &parsed.accepted, "consent": &parsed.consent} {
		if raw, exists := fields[key]; exists {
			var value *bool
			if json.Unmarshal(raw, &value) != nil || value == nil {
				return command{}, false
			}
			*target = *value
		}
	}
	if raw, exists := fields["intentExtract"]; exists {
		var ok bool
		parsed.extract, ok = parseExtraction(raw)
		if !ok {
			return command{}, false
		}
	}
	return parsed, true
}

func parseExtraction(raw json.RawMessage) (Extraction, bool) {
	fields := []string{
		"schemaVersion", "intent", "serviceCode", "requestedDate", "timePreference", "requestedStartTime",
		"petName", "petSpecies", "petSize", "escalationReason",
	}
	if _, ok := exactObject(raw, fields); !ok {
		return Extraction{}, false
	}
	var extract Extraction
	if json.Unmarshal(raw, &extract) != nil || extract.SchemaVersion != "1.0" {
		return Extraction{}, false
	}
	if !slices.Contains([]string{"service_question", "availability", "book", "reschedule", "cancel", "human_handoff", "unknown"}, extract.Intent) ||
		!oneOf(extract.ServiceCode, "bath", "groom") || !oneOf(extract.TimePreference, "morning", "afternoon", "evening", "any") ||
		!oneOf(extract.PetSpecies, "dog", "cat", "other") || !oneOf(extract.PetSize, "small", "medium", "large") ||
		!oneOf(extract.EscalationReason, "health_concern", "injury_or_complaint", "special_handling", "payment_or_refund", "unsupported_species", "customer_requested") ||
		(extract.Intent == "human_handoff") != (extract.EscalationReason != nil) {
		return Extraction{}, false
	}
	if !exactTime(extract.RequestedDate, "2006-01-02") || !exactTime(extract.RequestedStartTime, "15:04") {
		return Extraction{}, false
	}
	if extract.PetName != nil {
		name := *extract.PetName
		if name == "" || utf8.RuneCountInString(name) > 48 || strings.IndexFunc(name, func(r rune) bool { return r < 32 || r == 127 }) >= 0 {
			return Extraction{}, false
		}
	}
	return extract, true
}

func oneOf(value *string, allowed ...string) bool {
	return value == nil || slices.Contains(allowed, *value)
}

func exactTime(value *string, layout string) bool {
	if value == nil {
		return true
	}
	parsed, err := time.Parse(layout, *value)
	return err == nil && parsed.Format(layout) == *value
}
