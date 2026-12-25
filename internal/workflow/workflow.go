package workflow

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"
)

const (
	DemoTenant  = "demo-grooming-shop"
	DemoSlot    = "slot-20261208-1430"
	DemoStaff   = "staff-1"
	DemoClientA = "customer-a"
	DemoClientB = "customer-b"
	DemoClientC = "customer-c"
)

type Service struct {
	Code     string `json:"code"`
	Label    string `json:"label"`
	PriceFen int    `json:"priceFen"`
}

type Slot struct {
	ID       string    `json:"slotId"`
	Service  Service   `json:"service"`
	StartsAt time.Time `json:"startsAt"`
}

type Offer struct {
	ID        string    `json:"offerId"`
	ActorID   string    `json:"actorId"`
	Slot      Slot      `json:"slot"`
	ExpiresAt time.Time `json:"expiresAt"`
	State     string    `json:"state"`
	Waitlist  bool      `json:"fromWaitlist"`
}

type Booking struct {
	ID      string `json:"bookingId"`
	OfferID string `json:"offerId"`
	ActorID string `json:"actorId"`
	SlotID  string `json:"slotId"`
	State   string `json:"state"`
}

type WaitlistEntry struct {
	ActorID        string `json:"actorId"`
	SlotID         string `json:"slotId"`
	ConsentEventID string `json:"consentEventId"`
	State          string `json:"state"`
}

type AuditEntry struct {
	EventID    string    `json:"eventId"`
	TenantID   string    `json:"tenantId"`
	ActorID    string    `json:"actorId"`
	Type       string    `json:"type"`
	Code       string    `json:"code"`
	Effect     string    `json:"effect,omitempty"`
	RecordedAt time.Time `json:"recordedAt"`
}

type Result struct {
	OK       bool     `json:"ok"`
	Code     string   `json:"code"`
	Replayed bool     `json:"replayed"`
	IntakeID string   `json:"intakeId,omitempty"`
	Slots    []Slot   `json:"slots,omitempty"`
	Offer    *Offer   `json:"offer,omitempty"`
	Booking  *Booking `json:"booking,omitempty"`
}

type Snapshot struct {
	Catalog  []Service       `json:"catalog"`
	Bookings []Booking       `json:"bookings"`
	Waitlist []WaitlistEntry `json:"waitlist"`
	Audit    []AuditEntry    `json:"audit"`
}

type intake struct {
	actorID string
	extract Extraction
}

type state struct {
	intakes  map[string]intake
	offers   map[string]Offer
	bookings map[string]Booking
	waitlist []WaitlistEntry
}

type receipt struct {
	fingerprint [32]byte
	result      Result
}

// Workflow is a single-tenant in-memory demonstration. Session values are supplied
// by the local trusted fixture, which stands in for an authenticated ingress.
type Workflow struct {
	mu       sync.Mutex
	now      func() time.Time
	actors   map[string]string
	catalog  []Service
	slot     Slot
	state    state
	receipts map[string]receipt
	audit    []AuditEntry
}

func NewDemoWorkflow(now func() time.Time) *Workflow {
	if now == nil {
		now = time.Now
	}
	catalog := []Service{
		{Code: "bath", Label: "小型犬洗护", PriceFen: 7900},
		{Code: "groom", Label: "洗护造型", PriceFen: 15900},
	}
	zone := time.FixedZone("Asia/Shanghai", 8*60*60)
	return &Workflow{
		now: now, catalog: catalog,
		actors: map[string]string{
			DemoStaff: "staff", DemoClientA: "customer", DemoClientB: "customer", DemoClientC: "customer",
		},
		slot:     Slot{ID: DemoSlot, Service: catalog[0], StartsAt: time.Date(2026, time.December, 8, 14, 30, 0, 0, zone)},
		state:    state{intakes: make(map[string]intake), offers: make(map[string]Offer), bookings: make(map[string]Booking)},
		receipts: make(map[string]receipt),
	}
}

func success(code string) Result { return Result{OK: true, Code: code} }
func failure(code string) Result { return Result{Code: code} }

func copyResult(result Result) Result {
	result.Slots = slices.Clone(result.Slots)
	if result.Offer != nil {
		offer := *result.Offer
		result.Offer = &offer
	}
	if result.Booking != nil {
		booking := *result.Booking
		result.Booking = &booking
	}
	return result
}

func eventFingerprint(event Event, valid bool) [32]byte {
	// The wire values are normalized so whitespace and field order are immaterial.
	var payload any
	if !valid || json.Unmarshal(event.Data, &payload) != nil {
		payload = []byte(event.Data)
	}
	encoded, _ := json.Marshal([]any{event.TenantID, event.ActorID, event.Type, valid, payload})
	return sha256.Sum256(encoded)
}

func resourceID(kind, eventID string) string {
	return fmt.Sprintf("%s-%x", kind, sha256.Sum256([]byte(eventID)))
}

func (w *Workflow) Dispatch(session Session, event Event) Result {
	if !idPattern.MatchString(event.EventID) || !idPattern.MatchString(event.Type) {
		return failure("INVALID_EVENT_ENVELOPE")
	}
	if session.TenantID != DemoTenant || event.TenantID != session.TenantID || event.ActorID != session.ActorID {
		return failure("SESSION_MISMATCH")
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if _, known := w.actors[session.ActorID]; !known {
		return failure("ACTOR_NOT_FOUND")
	}

	parsed, valid := parseCommand(event.Type, event.Data)
	fingerprint := eventFingerprint(event, valid)
	if previous, exists := w.receipts[event.EventID]; exists {
		if previous.fingerprint != fingerprint {
			return failure("EVENT_ID_CONFLICT")
		}
		result := copyResult(previous.result)
		result.Replayed = true
		return result
	}

	now := w.now()
	result, effect := failure("INVALID_COMMAND"), ""
	if valid {
		expectedRole := "customer"
		if event.Type == "offer" || event.Type == "complete" {
			expectedRole = "staff"
		}
		if w.actors[session.ActorID] != expectedRole {
			result = failure("FORBIDDEN_ROLE")
		} else {
			// State and receipt are committed under one lock. A rejected command
			// leaves the domain state unchanged but contributes an audit receipt.
			staged := state{
				intakes: maps.Clone(w.state.intakes), offers: maps.Clone(w.state.offers),
				bookings: maps.Clone(w.state.bookings), waitlist: slices.Clone(w.state.waitlist),
			}
			result, effect = w.apply(&staged, event, parsed, now)
			if result.OK {
				w.state = staged
			}
		}
	}
	w.receipts[event.EventID] = receipt{fingerprint: fingerprint, result: copyResult(result)}
	w.audit = append(w.audit, AuditEntry{
		EventID: event.EventID, TenantID: session.TenantID, ActorID: session.ActorID,
		Type: event.Type, Code: result.Code, Effect: effect, RecordedAt: now,
	})
	return result
}

func (w *Workflow) apply(s *state, event Event, cmd command, now time.Time) (Result, string) {
	switch event.Type {
	case "intake":
		s.intakes[event.EventID] = intake{actorID: event.ActorID, extract: cmd.extract}
		result := success(intakeRoute(cmd.extract))
		result.IntakeID = event.EventID
		return result, ""
	case "query":
		return w.query(s, event.ActorID, cmd.intakeID, now), ""
	case "offer":
		return w.offer(s, event.EventID, cmd, now), ""
	case "confirm":
		return w.confirm(s, event.ActorID, event.EventID, cmd, now), ""
	case "waitlist":
		return w.joinWaitlist(s, event.ActorID, event.EventID, cmd, now), ""
	case "cancel":
		return w.cancel(s, event.ActorID, event.EventID, cmd, now)
	case "complete":
		return w.complete(s, cmd.bookingID, now), ""
	default:
		return failure("INVALID_COMMAND"), ""
	}
}

func intakeRoute(extract Extraction) string {
	if extract.Intent != "book" && extract.Intent != "availability" {
		return "INTAKE_HUMAN_REVIEW"
	}
	if extract.ServiceCode == nil || extract.RequestedDate == nil || extract.PetSpecies == nil || extract.PetSize == nil {
		return "INTAKE_NEEDS_DETAILS"
	}
	if *extract.PetSpecies != "dog" || *extract.PetSize != "small" {
		return "INTAKE_HUMAN_REVIEW"
	}
	return "INTAKE_READY"
}

func (w *Workflow) fits(request intake, now time.Time) bool {
	if intakeRoute(request.extract) != "INTAKE_READY" || !w.slot.StartsAt.After(now) {
		return false
	}
	extract := request.extract
	return *extract.ServiceCode == w.slot.Service.Code && *extract.RequestedDate == w.slot.StartsAt.Format("2006-01-02") &&
		oneOf(extract.RequestedStartTime, w.slot.StartsAt.Format("15:04")) && oneOf(extract.TimePreference, "afternoon", "any")
}

func occupied(s *state) bool {
	for _, booking := range s.bookings {
		if booking.State == "booked" || booking.State == "completed" {
			return true
		}
	}
	return false
}

func priorityHeld(s *state, now time.Time) bool {
	for _, offer := range s.offers {
		if offer.Waitlist && offer.State == "pending" && offer.ExpiresAt.After(now) {
			return true
		}
	}
	return false
}

func (w *Workflow) query(s *state, actorID, intakeID string, now time.Time) Result {
	request, exists := s.intakes[intakeID]
	if !exists || request.actorID != actorID {
		return failure("INTAKE_NOT_OWNED")
	}
	if route := intakeRoute(request.extract); route != "INTAKE_READY" {
		return failure(route)
	}
	result := success("AVAILABILITY_CHECKED")
	if w.fits(request, now) && !occupied(s) && !priorityHeld(s, now) {
		result.Slots = []Slot{w.slot}
	}
	return result
}

func (w *Workflow) createOffer(s *state, id, actorID string, waitlist bool, now time.Time) Offer {
	expires := now.Add(20 * time.Minute)
	if w.slot.StartsAt.Before(expires) {
		expires = w.slot.StartsAt
	}
	offer := Offer{ID: id, ActorID: actorID, Slot: w.slot, ExpiresAt: expires, State: "pending", Waitlist: waitlist}
	s.offers[id] = offer
	return offer
}

func (w *Workflow) offer(s *state, eventID string, cmd command, now time.Time) Result {
	request, exists := s.intakes[cmd.intakeID]
	if !exists {
		return failure("INTAKE_NOT_FOUND")
	}
	if route := intakeRoute(request.extract); route != "INTAKE_READY" {
		return failure(route)
	}
	if cmd.slotID != w.slot.ID || !w.fits(request, now) {
		return failure("SLOT_MISMATCH")
	}
	if occupied(s) || priorityHeld(s, now) {
		return failure("SLOT_UNAVAILABLE")
	}
	for _, offer := range s.offers {
		if offer.ActorID == request.actorID && offer.State == "pending" && offer.ExpiresAt.After(now) {
			return failure("OFFER_ALREADY_PENDING")
		}
	}
	offer := w.createOffer(s, resourceID("offer", eventID), request.actorID, false, now)
	return Result{OK: true, Code: "OFFER_ISSUED", Offer: &offer}
}

func (w *Workflow) confirm(s *state, actorID, eventID string, cmd command, now time.Time) Result {
	offer, exists := s.offers[cmd.offerID]
	if !exists || offer.ActorID != actorID {
		return failure("OFFER_NOT_OWNED")
	}
	if !cmd.accepted {
		return failure("EXPLICIT_ACCEPTANCE_REQUIRED")
	}
	if offer.State != "pending" || !offer.ExpiresAt.After(now) {
		return failure("OFFER_INACTIVE")
	}
	if occupied(s) {
		return failure("SLOT_UNAVAILABLE")
	}
	booking := Booking{
		ID: resourceID("booking", eventID), OfferID: offer.ID, ActorID: actorID, SlotID: w.slot.ID, State: "booked",
	}
	s.bookings[booking.ID] = booking
	offer.State = "booked"
	s.offers[offer.ID] = offer
	if offer.Waitlist {
		for i := range s.waitlist {
			if s.waitlist[i].ActorID == actorID && s.waitlist[i].State == "offered" {
				s.waitlist[i].State = "fulfilled"
				break
			}
		}
	}
	return Result{OK: true, Code: "BOOKED", Booking: &booking}
}

func (w *Workflow) joinWaitlist(s *state, actorID, eventID string, cmd command, now time.Time) Result {
	request, exists := s.intakes[cmd.intakeID]
	if !exists || request.actorID != actorID {
		return failure("INTAKE_NOT_OWNED")
	}
	if !cmd.consent {
		return failure("EXPLICIT_CONSENT_REQUIRED")
	}
	if cmd.slotID != w.slot.ID || !w.fits(request, now) {
		return failure("SLOT_MISMATCH")
	}
	if !occupied(s) && !priorityHeld(s, now) {
		return failure("SLOT_STILL_AVAILABLE")
	}
	for _, booking := range s.bookings {
		if booking.ActorID == actorID && booking.State == "booked" {
			return failure("ALREADY_BOOKED")
		}
	}
	for _, entry := range s.waitlist {
		if entry.ActorID == actorID {
			return failure("ALREADY_WAITLISTED")
		}
	}
	s.waitlist = append(s.waitlist, WaitlistEntry{
		ActorID: actorID, SlotID: w.slot.ID, ConsentEventID: eventID, State: "waiting",
	})
	return success("WAITLISTED")
}

func (w *Workflow) cancel(s *state, actorID, eventID string, cmd command, now time.Time) (Result, string) {
	booking, exists := s.bookings[cmd.bookingID]
	if !exists || booking.ActorID != actorID {
		return failure("BOOKING_NOT_OWNED"), ""
	}
	if !cmd.accepted {
		return failure("EXPLICIT_ACCEPTANCE_REQUIRED"), ""
	}
	if booking.State != "booked" || !w.slot.StartsAt.After(now) {
		return failure("BOOKING_INACTIVE"), ""
	}
	booking.State = "cancelled"
	s.bookings[booking.ID] = booking
	for id, offer := range s.offers {
		if offer.State == "pending" {
			offer.State = "superseded"
			s.offers[id] = offer
		}
	}
	effect := ""
	for i := range s.waitlist {
		if s.waitlist[i].State == "waiting" {
			s.waitlist[i].State = "offered"
			w.createOffer(s, resourceID("offer", eventID), s.waitlist[i].ActorID, true, now)
			effect = "WAITLIST_OFFER_ISSUED"
			break
		}
	}
	// A cancellation receipt never includes a different customer's offer.
	return Result{OK: true, Code: "CANCELLED", Booking: &booking}, effect
}

func (w *Workflow) complete(s *state, bookingID string, now time.Time) Result {
	booking, exists := s.bookings[bookingID]
	if !exists || booking.State != "booked" {
		return failure("BOOKING_INACTIVE")
	}
	if w.slot.StartsAt.After(now) {
		return failure("SERVICE_NOT_STARTED")
	}
	booking.State = "completed"
	s.bookings[bookingID] = booking
	return Result{OK: true, Code: "COMPLETED", Booking: &booking}
}

func (w *Workflow) OffersFor(session Session) []Offer {
	w.mu.Lock()
	defer w.mu.Unlock()
	offers := make([]Offer, 0)
	if session.TenantID != DemoTenant || w.actors[session.ActorID] != "customer" {
		return offers
	}
	now := w.now()
	for _, offer := range w.state.offers {
		if offer.ActorID == session.ActorID && offer.State == "pending" && offer.ExpiresAt.After(now) {
			offers = append(offers, offer)
		}
	}
	slices.SortFunc(offers, func(a, b Offer) int { return strings.Compare(a.ID, b.ID) })
	return offers
}

// Snapshot is used by local tests and the demo trace. It is not a customer endpoint.
func (w *Workflow) Snapshot() Snapshot {
	w.mu.Lock()
	defer w.mu.Unlock()
	bookings := make([]Booking, 0, len(w.state.bookings))
	for _, booking := range w.state.bookings {
		bookings = append(bookings, booking)
	}
	slices.SortFunc(bookings, func(a, b Booking) int { return strings.Compare(a.ID, b.ID) })
	return Snapshot{
		Catalog: slices.Clone(w.catalog), Bookings: bookings,
		Waitlist: slices.Clone(w.state.waitlist), Audit: slices.Clone(w.audit),
	}
}
