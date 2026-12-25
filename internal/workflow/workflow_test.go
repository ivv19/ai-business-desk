package workflow

import (
	"encoding/json"
	"fmt"
	"sync"
	"testing"
	"time"
)

func fixtureNow() time.Time {
	return time.Date(2026, time.December, 5, 12, 0, 0, 0, time.FixedZone("Asia/Shanghai", 8*60*60))
}

func byActor(actor string) Session { return Session{TenantID: DemoTenant, ActorID: actor} }

func eventFor(id, actor, kind, raw string) Event {
	return Event{EventID: id, TenantID: DemoTenant, ActorID: actor, Type: kind, Data: json.RawMessage(raw)}
}

func expect(t *testing.T, w *Workflow, id, actor, kind, raw, code string) Result {
	t.Helper()
	result := w.Dispatch(byActor(actor), eventFor(id, actor, kind, raw))
	if result.Code != code {
		t.Fatalf("%s: got %s, want %s", id, result.Code, code)
	}
	return result
}

const validIntake = `{"intentExtract":{
  "schemaVersion":"1.0","intent":"book","serviceCode":"bath","requestedDate":"2026-12-08",
  "timePreference":"afternoon","requestedStartTime":null,"petName":"小曲奇","petSpecies":"dog",
  "petSize":"small","escalationReason":null
}}`

func initialOffer(t *testing.T, w *Workflow, actor, prefix string) *Offer {
	t.Helper()
	intakeID := prefix + "-intake"
	expect(t, w, intakeID, actor, "intake", validIntake, "INTAKE_READY")
	data := fmt.Sprintf(`{"intakeId":%q,"slotId":%q}`, intakeID, DemoSlot)
	return expect(t, w, prefix+"-offer", DemoStaff, "offer", data, "OFFER_ISSUED").Offer
}

func TestConcurrentConfirmationClaimsSlotOnce(t *testing.T) {
	w := NewDemoWorkflow(fixtureNow)
	a := initialOffer(t, w, DemoClientA, "a")
	b := initialOffer(t, w, DemoClientB, "b")
	start := make(chan struct{})
	results := make(chan Result, 2)
	var group sync.WaitGroup
	for _, offer := range []*Offer{a, b} {
		group.Add(1)
		go func(offer *Offer) {
			defer group.Done()
			<-start
			data := fmt.Sprintf(`{"offerId":%q,"accepted":true}`, offer.ID)
			results <- w.Dispatch(byActor(offer.ActorID), eventFor(offer.ActorID+"-confirm", offer.ActorID, "confirm", data))
		}(offer)
	}
	close(start)
	group.Wait()
	close(results)
	counts := make(map[string]int)
	for result := range results {
		counts[result.Code]++
	}
	if counts["BOOKED"] != 1 || counts["SLOT_UNAVAILABLE"] != 1 || len(w.Snapshot().Bookings) != 1 {
		t.Fatalf("expected one winner for one slot, got %v", counts)
	}
}

func TestConfirmationReplayAndAuthorization(t *testing.T) {
	w := NewDemoWorkflow(fixtureNow)
	offer := initialOffer(t, w, DemoClientA, "a")
	accepted := fmt.Sprintf(`{"offerId":%q,"accepted":true}`, offer.ID)
	expect(t, w, "foreign", DemoClientB, "confirm", accepted, "OFFER_NOT_OWNED")
	spoof := w.Dispatch(byActor(DemoClientB), eventFor("spoof", DemoClientA, "confirm", accepted))
	if spoof.Code != "SESSION_MISMATCH" {
		t.Fatalf("session spoof got %s", spoof.Code)
	}
	expect(t, w, "null-acceptance", DemoClientA, "confirm", fmt.Sprintf(`{"offerId":%q,"accepted":null}`, offer.ID), "INVALID_COMMAND")
	first := expect(t, w, "accept-a", DemoClientA, "confirm", accepted, "BOOKED")
	id := first.Booking.ID
	first.Booking.ID = "client-mutation"
	reordered := fmt.Sprintf(`{ "accepted" : true, "offerId" : %q }`, offer.ID)
	replay := expect(t, w, "accept-a", DemoClientA, "confirm", reordered, "BOOKED")
	if !replay.Replayed || replay.Booking.ID != id {
		t.Fatalf("wrong cached receipt: %+v", replay)
	}
	duplicate := fmt.Sprintf(`{"offerId":%q,"accepted":false,"accepted":true}`, offer.ID)
	expect(t, w, "accept-a", DemoClientA, "confirm", duplicate, "EVENT_ID_CONFLICT")
	expect(t, w, "fresh-duplicate", DemoClientA, "confirm", duplicate, "INVALID_COMMAND")
	state := w.Snapshot()
	if len(state.Bookings) != 1 || len(state.Audit) != 6 || state.Bookings[0].ID != id {
		t.Fatalf("unexpected state after replay and rejected actions: %+v", state)
	}
}

func TestWaitlistOwnershipHoldAndCompletion(t *testing.T) {
	now := fixtureNow()
	w := NewDemoWorkflow(func() time.Time { return now })
	a := initialOffer(t, w, DemoClientA, "a")
	b := initialOffer(t, w, DemoClientB, "b")
	expect(t, w, "c-intake", DemoClientC, "intake", validIntake, "INTAKE_READY")
	first := expect(t, w, "a-confirm", DemoClientA, "confirm", fmt.Sprintf(`{"offerId":%q,"accepted":true}`, a.ID), "BOOKED")
	for _, join := range []struct{ prefix, actor, value, code string }{
		{"c", DemoClientC, "false", "EXPLICIT_CONSENT_REQUIRED"}, {"b", DemoClientB, "true", "WAITLISTED"},
	} {
		expect(t, w, join.prefix+"-join", join.actor, "waitlist",
			fmt.Sprintf(`{"intakeId":%q,"slotId":%q,"consent":%s}`, join.prefix+"-intake", DemoSlot, join.value), join.code)
	}
	cancel := expect(t, w, "a-cancel", DemoClientA, "cancel", fmt.Sprintf(`{"bookingId":%q,"accepted":true}`, first.Booking.ID), "CANCELLED")
	if cancel.Offer != nil || len(w.OffersFor(byActor(DemoClientC))) != 0 || len(w.Snapshot().Bookings) != 1 {
		t.Fatal("cancellation leaked an offer or created an unauthorized booking")
	}
	promoted := w.OffersFor(byActor(DemoClientB))
	if len(promoted) != 1 || !promoted[0].Waitlist {
		t.Fatalf("missing waitlist offer: %+v", promoted)
	}
	expect(t, w, "c-offer-blocked", DemoStaff, "offer", fmt.Sprintf(`{"intakeId":"c-intake","slotId":%q}`, DemoSlot), "SLOT_UNAVAILABLE")
	expect(t, w, "b-stale", DemoClientB, "confirm", fmt.Sprintf(`{"offerId":%q,"accepted":true}`, b.ID), "OFFER_INACTIVE")
	second := expect(t, w, "b-confirm", DemoClientB, "confirm", fmt.Sprintf(`{"offerId":%q,"accepted":true}`, promoted[0].ID), "BOOKED")
	bookingData := fmt.Sprintf(`{"bookingId":%q}`, second.Booking.ID)
	expect(t, w, "b-fake-completion", DemoClientB, "complete", bookingData, "FORBIDDEN_ROLE")
	expect(t, w, "staff-early", DemoStaff, "complete", bookingData, "SERVICE_NOT_STARTED")
	now = promoted[0].Slot.StartsAt.Add(time.Hour)
	expect(t, w, "staff-completed", DemoStaff, "complete", bookingData, "COMPLETED")
	state := w.Snapshot()
	states := make(map[string]string)
	for _, booking := range state.Bookings {
		states[booking.ActorID] = booking.State
	}
	if len(state.Waitlist) != 1 || state.Waitlist[0].State != "fulfilled" || states[DemoClientA] != "cancelled" || states[DemoClientB] != "completed" {
		t.Fatalf("unexpected booking lifecycle: %+v", state)
	}
}

func TestOfferExpiresAndHumanReviewCannotOffer(t *testing.T) {
	now := fixtureNow()
	w := NewDemoWorkflow(func() time.Time { return now })
	offer := initialOffer(t, w, DemoClientA, "a")
	now = offer.ExpiresAt
	expect(t, w, "late", DemoClientA, "confirm", fmt.Sprintf(`{"offerId":%q,"accepted":true}`, offer.ID), "OFFER_INACTIVE")
	handoff := `{"intentExtract":{"schemaVersion":"1.0","intent":"human_handoff","serviceCode":null,
		"requestedDate":null,"timePreference":null,"requestedStartTime":null,"petName":null,
		"petSpecies":"dog","petSize":null,"escalationReason":"health_concern"}}`
	expect(t, w, "health", DemoClientB, "intake", handoff, "INTAKE_HUMAN_REVIEW")
	expect(t, w, "health-offer", DemoStaff, "offer", fmt.Sprintf(`{"intakeId":"health","slotId":%q}`, DemoSlot), "INTAKE_HUMAN_REVIEW")
	if len(w.Snapshot().Bookings) != 0 {
		t.Fatal("expired or review-only intake created a booking")
	}
}
