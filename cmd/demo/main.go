package main

import (
	"encoding/json"
	"fmt"
	"os"
	"time"

	"pet-grooming-agent/internal/workflow"
)

type traceEntry struct {
	EventID string `json:"eventId"`
	ActorID string `json:"actorId"`
	Type    string `json:"type"`
	workflow.Result
}

type demonstration struct {
	workflow.Snapshot
	Verification  string         `json:"verification"`
	Trace         []traceEntry   `json:"trace"`
	WaitlistOffer workflow.Offer `json:"waitlistOfferSeenByItsOwner"`
}

func stringRef(value string) *string { return &value }

func bookingRequest(petName string) workflow.Extraction {
	return workflow.Extraction{
		SchemaVersion: "1.0", Intent: "book", ServiceCode: stringRef("bath"), RequestedDate: stringRef("2026-12-08"),
		TimePreference: stringRef("afternoon"), PetName: &petName, PetSpecies: stringRef("dog"), PetSize: stringRef("small"),
	}
}

func run() (demonstration, error) {
	zone := time.FixedZone("Asia/Shanghai", 8*60*60)
	now := time.Date(2026, time.December, 5, 12, 0, 0, 0, zone)
	engine := workflow.NewDemoWorkflow(func() time.Time { return now })
	a, b, c, staff := workflow.DemoClientA, workflow.DemoClientB, workflow.DemoClientC, workflow.DemoStaff
	session := func(actor string) workflow.Session {
		return workflow.Session{TenantID: workflow.DemoTenant, ActorID: actor}
	}
	var demo demonstration
	var verificationError error
	step := func(id, actor, kind string, data map[string]any, expected string) workflow.Result {
		encoded, err := json.Marshal(data)
		if err != nil {
			verificationError = err
			return workflow.Result{}
		}
		event := workflow.Event{EventID: id, TenantID: workflow.DemoTenant, ActorID: actor, Type: kind, Data: encoded}
		result := engine.Dispatch(session(actor), event)
		if result.Code != expected && verificationError == nil {
			verificationError = fmt.Errorf("%s: expected %s, got %s", id, expected, result.Code)
		}
		demo.Trace = append(demo.Trace, traceEntry{EventID: id, ActorID: actor, Type: kind, Result: result})
		return result
	}

	step("a-intake", a, "intake", map[string]any{"intentExtract": bookingRequest("小曲奇")}, "INTAKE_READY")
	step("b-intake", b, "intake", map[string]any{"intentExtract": bookingRequest("小麦")}, "INTAKE_READY")
	step("c-intake", c, "intake", map[string]any{"intentExtract": bookingRequest("云朵")}, "INTAKE_READY")
	available := step("a-query", a, "query", map[string]any{"intakeId": "a-intake"}, "AVAILABILITY_CHECKED")
	if len(available.Slots) != 1 || available.Slots[0].ID != workflow.DemoSlot {
		return demonstration{}, fmt.Errorf("expected the single available fixture slot")
	}
	firstOffer := step("a-offer", staff, "offer", map[string]any{"intakeId": "a-intake", "slotId": workflow.DemoSlot}, "OFFER_ISSUED")
	secondOffer := step("b-offer", staff, "offer", map[string]any{"intakeId": "b-intake", "slotId": workflow.DemoSlot}, "OFFER_ISSUED")
	if verificationError != nil {
		return demonstration{}, verificationError
	}
	acceptA := map[string]any{"offerId": firstOffer.Offer.ID, "accepted": true}
	step("wrong-owner", b, "confirm", acceptA, "OFFER_NOT_OWNED")
	step("decline-a", a, "confirm", map[string]any{"offerId": firstOffer.Offer.ID, "accepted": false}, "EXPLICIT_ACCEPTANCE_REQUIRED")
	first := step("a-confirm", a, "confirm", acceptA, "BOOKED")
	replay := step("a-confirm", a, "confirm", acceptA, "BOOKED")
	if verificationError != nil {
		return demonstration{}, verificationError
	}
	if !replay.Replayed || first.Booking.ID != replay.Booking.ID {
		return demonstration{}, fmt.Errorf("replay did not return the original booking")
	}
	step("a-confirm", b, "confirm", acceptA, "EVENT_ID_CONFLICT")
	acceptBOriginal := map[string]any{"offerId": secondOffer.Offer.ID, "accepted": true}
	step("slot-conflict", b, "confirm", acceptBOriginal, "SLOT_UNAVAILABLE")
	bookingA := map[string]any{"bookingId": first.Booking.ID, "accepted": true}
	step("wrong-canceller", c, "cancel", bookingA, "BOOKING_NOT_OWNED")
	step("c-declines-waitlist", c, "waitlist", map[string]any{"intakeId": "c-intake", "slotId": workflow.DemoSlot, "consent": false}, "EXPLICIT_CONSENT_REQUIRED")
	step("b-joins-waitlist", b, "waitlist", map[string]any{"intakeId": "b-intake", "slotId": workflow.DemoSlot, "consent": true}, "WAITLISTED")
	cancelled := step("a-cancel", a, "cancel", bookingA, "CANCELLED")
	if verificationError != nil {
		return demonstration{}, verificationError
	}
	visible := engine.OffersFor(session(b))
	if cancelled.Offer != nil || len(engine.OffersFor(session(c))) != 0 || len(visible) != 1 || !visible[0].Waitlist || visible[0].ActorID != b {
		return demonstration{}, fmt.Errorf("the new waitlist offer was not restricted to its owner")
	}
	if len(engine.Snapshot().Bookings) != 1 {
		return demonstration{}, fmt.Errorf("waitlist offer must await customer confirmation")
	}
	demo.WaitlistOffer = visible[0]
	step("old-b-offer", b, "confirm", acceptBOriginal, "OFFER_INACTIVE")
	second := step("b-confirm", b, "confirm", map[string]any{"offerId": visible[0].ID, "accepted": true}, "BOOKED")
	if verificationError != nil {
		return demonstration{}, verificationError
	}
	bookingB := map[string]any{"bookingId": second.Booking.ID}
	step("b-forbidden-complete", b, "complete", bookingB, "FORBIDDEN_ROLE")
	step("staff-early-complete", staff, "complete", bookingB, "SERVICE_NOT_STARTED")
	now = time.Date(2026, time.December, 8, 15, 30, 0, 0, zone)
	step("staff-complete", staff, "complete", bookingB, "COMPLETED")
	if verificationError != nil {
		return demonstration{}, verificationError
	}
	demo.Snapshot = engine.Snapshot()
	if len(demo.Bookings) != 2 || len(demo.Waitlist) != 1 || demo.Waitlist[0].ConsentEventID != "b-joins-waitlist" ||
		demo.Waitlist[0].State != "fulfilled" || len(demo.Audit) != len(demo.Trace)-2 {
		return demonstration{}, fmt.Errorf("unexpected final state or duplicate audit entry")
	}
	demo.Verification = "passed"
	return demo, nil
}

func main() {
	demo, err := run()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	encoder := json.NewEncoder(os.Stdout)
	encoder.SetIndent("", "  ")
	if err := encoder.Encode(demo); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
