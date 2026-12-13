package broker_test

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/masterkeysrd/tasksmith/internal/core/uuid"
	"github.com/masterkeysrd/tasksmith/internal/daemon/broker"
)

type testEvent struct{ name string }

func (e testEvent) EventType() string { return e.name }

func registered(t *testing.T, b *broker.Broker, id string) *broker.Subscriber {
	t.Helper()

	sub := broker.NewSubscriber(id)
	if err := b.Add(sub); err != nil {
		t.Fatalf("Add(%q): %v", id, err)
	}

	return sub
}

func receive(t *testing.T, sub *broker.Subscriber) broker.Message {
	t.Helper()

	select {
	case message := <-sub.Ch():
		return message
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for a message")
		return broker.Message{}
	}
}

func assertNothing(t *testing.T, sub *broker.Subscriber) {
	t.Helper()

	select {
	case message := <-sub.Ch():
		t.Fatalf("unexpected message: %+v", message)
	default:
	}
}

func TestPublishDeliversOnlyToExactTopic(t *testing.T) {
	b := broker.New()

	sub := registered(t, b, "c1")
	if _, err := sub.Subscribe("sessions.updates"); err != nil {
		t.Fatal(err)
	}

	b.Publish("sessions.updates", testEvent{"created"})

	got := receive(t, sub)
	if got.Topic != "sessions.updates" || got.Event.EventType() != "created" {
		t.Errorf("message = %+v", got)
	}

	// Neither a longer, a shorter nor a different topic matches.
	for _, topic := range []string{"sessions.updates.extra", "sessions", "sessions.other", "session.updates"} {
		b.Publish(topic, testEvent{"x"})
	}
	assertNothing(t, sub)
}

func TestSubscribeAndUnsubscribeIncrementally(t *testing.T) {
	b := broker.New()
	sub := registered(t, b, "c1")
	other := registered(t, b, "c2")

	// updates, then session x, then y, then z, then leave x.
	for _, topic := range []string{"sessions.updates", "sessions.x", "sessions.y", "sessions.z"} {
		if added, err := sub.Subscribe(topic); err != nil || !slices.Equal(added, []string{topic}) {
			t.Fatalf("Subscribe(%q) = %v, %v", topic, added, err)
		}
	}

	if removed := sub.Unsubscribe("sessions.x"); !slices.Equal(removed, []string{"sessions.x"}) {
		t.Fatalf("Unsubscribe removed %v", removed)
	}

	if _, err := other.Subscribe("sessions.x"); err != nil {
		t.Fatal(err)
	}

	b.Publish("sessions.x", testEvent{"x"})
	b.Publish("sessions.y", testEvent{"y"})
	b.Publish("sessions.z", testEvent{"z"})
	b.Publish("sessions.updates", testEvent{"u"})

	var got []string
	for range 3 {
		got = append(got, receive(t, sub).Event.EventType())
	}

	if want := []string{"y", "z", "u"}; !slices.Equal(got, want) {
		t.Errorf("subscriber received %v, want %v (nothing from x)", got, want)
	}
	assertNothing(t, sub)

	if message := receive(t, other); message.Event.EventType() != "x" {
		t.Errorf("the other subscriber got %+v, want x", message)
	}

	if want := []string{"sessions.updates", "sessions.y", "sessions.z"}; !slices.Equal(sub.Topics(), want) {
		t.Errorf("Topics = %v, want %v", sub.Topics(), want)
	}
}

func TestSubscribeIsIdempotentAndReportsWhatWasAdded(t *testing.T) {
	b := broker.New()
	sub := registered(t, b, "c1")

	added, err := sub.Subscribe("a.b", "a.c", "a.b")
	if err != nil || !slices.Equal(added, []string{"a.b", "a.c"}) {
		t.Fatalf("Subscribe = %v, %v", added, err)
	}

	if added, _ := sub.Subscribe("a.b"); len(added) != 0 {
		t.Errorf("resubscribing added %v", added)
	}

	if removed := sub.Unsubscribe("never.subscribed"); len(removed) != 0 {
		t.Errorf("Unsubscribe removed %v", removed)
	}

	// A subscribed subscriber gets each message once however often it subscribed.
	b.Publish("a.b", testEvent{"once"})
	receive(t, sub)
	assertNothing(t, sub)
}

func TestSubscribeRejectsInvalidTopicsWithoutAddingAny(t *testing.T) {
	b := broker.New()
	sub := registered(t, b, "c1")

	for _, topic := range []string{"", "a..b", ".a", "a.", "a b", "a.*", "a.>", "*"} {
		if _, err := sub.Subscribe("good.topic", topic); !errors.Is(err, broker.ErrInvalidTopic) {
			t.Errorf("Subscribe(%q) error = %v, want ErrInvalidTopic", topic, err)
		}
	}

	if topics := sub.Topics(); len(topics) != 0 {
		t.Errorf("a rejected subscribe added %v", topics)
	}
}

func TestSubscribeEnforcesTheTopicLimit(t *testing.T) {
	b := broker.New()
	sub := registered(t, b, "c1")

	all := make([]string, broker.MaxTopics)
	for i := range all {
		all[i] = fmt.Sprintf("t.%d", i)
	}

	if _, err := sub.Subscribe(all...); err != nil {
		t.Fatalf("subscribing up to the limit: %v", err)
	}

	if _, err := sub.Subscribe("t.one.more"); !errors.Is(err, broker.ErrTooManyTopics) {
		t.Errorf("error = %v, want ErrTooManyTopics", err)
	}
	// Topics already held do not count again.
	if _, err := sub.Subscribe(all[0]); err != nil {
		t.Errorf("resubscribing a held topic at the limit: %v", err)
	}
}

func TestSubscriberMustBeRegisteredToSubscribe(t *testing.T) {
	sub := broker.NewSubscriber("loose")
	if _, err := sub.Subscribe("a.b"); !errors.Is(err, broker.ErrNotRegistered) {
		t.Errorf("error = %v, want ErrNotRegistered", err)
	}

	b := broker.New()
	registered(t, b, "dup")

	if err := b.Add(broker.NewSubscriber("dup")); !errors.Is(err, broker.ErrExists) {
		t.Errorf("duplicate ID error = %v, want ErrExists", err)
	}
	other := broker.New()

	member := registered(t, b, "member")
	if err := other.Add(member); err == nil {
		t.Error("a subscriber was added to two brokers")
	}
}

func TestSlowSubscriberIsClosedNotSilentlyDropped(t *testing.T) {
	b := broker.New()
	slow := registered(t, b, "slow")

	healthy := registered(t, b, "healthy")
	for _, c := range []*broker.Subscriber{slow, healthy} {
		if _, err := c.Subscribe("stream"); err != nil {
			t.Fatal(err)
		}
	}

	for i := range cap(slow.Ch()) {
		b.Publish("stream", testEvent{fmt.Sprint(i)})
		// The healthy subscriber keeps up.
		receive(t, healthy)
	}

	if slow.Err() != nil {
		t.Fatalf("the subscriber closed with a full buffer but no overflow: %v", slow.Err())
	}

	b.Publish("stream", testEvent{"one too many"})

	select {
	case <-slow.Done():
	default:
		t.Fatal("the slow subscriber was not closed")
	}

	if !errors.Is(slow.Err(), broker.ErrOverflow) {
		t.Errorf("slow subscriber error = %v, want ErrOverflow", slow.Err())
	}

	if _, ok := b.Get("slow"); ok {
		t.Error("the slow subscriber is still registered")
	}

	if receive(t, healthy).Event.EventType() != "one too many" {
		t.Error("the healthy subscriber missed the message")
	}

	if b.Len() != 1 {
		t.Errorf("Len = %d, want 1", b.Len())
	}
	// Later publishes no longer reach it.
	b.Publish("stream", testEvent{"after"})

	if receive(t, healthy).Event.EventType() != "after" {
		t.Error("healthy subscriber missed message after slow subscriber overflowed")
	}
}

func TestCloseReleasesSubscriptionsAndIsIdempotent(t *testing.T) {
	b := broker.New()

	sub := registered(t, b, "c1")
	if _, err := sub.Subscribe("a.b"); err != nil {
		t.Fatal(err)
	}

	sub.Close()
	sub.Close()
	b.Remove(sub)

	select {
	case <-sub.Done():
	default:
		t.Fatal("Done is not closed after Close")
	}

	if !errors.Is(sub.Err(), broker.ErrClosed) {
		t.Errorf("Err = %v, want ErrClosed", sub.Err())
	}
	b.Publish("a.b", testEvent{"x"})
	assertNothing(t, sub)

	if _, err := sub.Subscribe("c.d"); !errors.Is(err, broker.ErrClosed) {
		t.Errorf("Subscribe after Close = %v, want ErrClosed", err)
	}

	if b.Len() != 0 || b.HasSubscribers("a.b") {
		t.Errorf("broker kept subscriptions after close: %d registered subscribers", b.Len())
	}
}

func TestConcurrentPublishSubscribeAndClose(t *testing.T) {
	b := broker.New()
	var wg sync.WaitGroup
	stop := make(chan struct{})

	for range 4 {
		wg.Go(func() {
			for n := 0; ; n++ {
				select {
				case <-stop:
					return
				default:
				}
				b.Publish(fmt.Sprintf("topic.%d", n%3), testEvent{"x"})
			}
		})
	}

	for i := range 20 {
		wg.Go(func() {
			sub := broker.NewSubscriber(fmt.Sprintf("c%d", i))
			if err := b.Add(sub); err != nil {
				t.Errorf("Add: %v", err)
				return
			}

			for n := range 50 {
				_, _ = sub.Subscribe(fmt.Sprintf("topic.%d", n%3))
				sub.Unsubscribe(fmt.Sprintf("topic.%d", (n+1)%3))

				select {
				case <-sub.Ch():
				default:
				}
			}
			sub.Close()
		})
	}
	time.Sleep(50 * time.Millisecond)
	close(stop)
	wg.Wait()

	if b.Len() != 0 {
		t.Errorf("%d subscribers left registered", b.Len())
	}
}

func TestValidateTopic(t *testing.T) {
	for _, topic := range []string{"sessions.updates", "sessions.01a1676e-a6a2-7674-885b-d7c76662ad85", "a"} {
		if err := broker.ValidateTopic(topic); err != nil {
			t.Errorf("ValidateTopic(%q) = %v", topic, err)
		}
	}
}

func TestMonotonicUUIDv7Publish(t *testing.T) {
	b := broker.New()

	sub := registered(t, b, "c1")
	if _, err := sub.Subscribe("test.mono"); err != nil {
		t.Fatal(err)
	}

	const count = 500

	var publishers sync.WaitGroup
	for i := range count {
		publishers.Go(func() {
			b.Publish("test.mono", testEvent{fmt.Sprintf("e-%d", i)})
		})
	}
	publishers.Wait()

	var lastID string

	for i := range count {
		msg := receive(t, sub)
		if !uuid.Validate(msg.ID) {
			t.Fatalf("msg[%d] invalid UUIDv7: %q", i, msg.ID)
		}

		if lastID != "" && msg.ID <= lastID {
			t.Fatalf("msg[%d] ID %q not strictly greater than previous %q", i, msg.ID, lastID)
		}
		lastID = msg.ID
	}
}

func TestIdleRingSweepPreservesActiveReplay(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		b := broker.New(broker.WithIdleTTL(time.Minute))

		sub := registered(t, b, "active")
		if _, err := sub.Subscribe("kept", "dropped"); err != nil {
			t.Fatal(err)
		}
		cursor := uuid.NewString()
		b.Publish("kept", testEvent{"active"})
		b.Publish("dropped", testEvent{"inactive"})
		sub.Unsubscribe("dropped")
		synctest.Sleep(2 * time.Minute)

		replay := registered(t, b, "replay")
		if _, err := replay.SubscribeSince(cursor, "dropped"); !errors.Is(err, broker.ErrNeedSync) {
			t.Fatalf("lost replay did not request a fresh snapshot: %v", err)
		}

		if _, err := replay.SubscribeSince(cursor, "kept"); err != nil {
			t.Fatal(err)
		}

		if msg := receive(t, replay); msg.Event.EventType() != "active" || msg.ID <= cursor {
			t.Fatalf("unexpected replay: %+v", msg)
		}
	})
}

func TestSubscribeSinceReplay(t *testing.T) {
	b := broker.New()

	sub1 := registered(t, b, "c1")
	if _, err := sub1.Subscribe("test.replay"); err != nil {
		t.Fatal(err)
	}

	const total = 5
	var ids []string

	for i := range total {
		b.Publish("test.replay", testEvent{fmt.Sprintf("e-%d", i)})
		msg := receive(t, sub1)
		ids = append(ids, msg.ID)
	}

	// sub2 subscribes since ids[1] (message 1), expecting messages 2, 3, 4
	sub2 := registered(t, b, "c2")

	added, err := sub2.SubscribeSince(ids[1], "test.replay")
	if err != nil {
		t.Fatalf("SubscribeSince: %v", err)
	}

	if !slices.Equal(added, []string{"test.replay"}) {
		t.Errorf("added = %v, want [test.replay]", added)
	}

	for i := 2; i < total; i++ {
		msg := receive(t, sub2)
		if msg.ID != ids[i] {
			t.Errorf("expected msg.ID = %q, got %q", ids[i], msg.ID)
		}

		if msg.Event.EventType() != fmt.Sprintf("e-%d", i) {
			t.Errorf("expected event e-%d, got %s", i, msg.Event.EventType())
		}
	}
	assertNothing(t, sub2)
}

func TestSubscribeSinceNeedSync(t *testing.T) {
	b := broker.New(broker.WithTopicBufferSize(func(topic string) int {
		return 3
	}))

	sub1 := registered(t, b, "c1")
	if _, err := sub1.Subscribe("test.needsync"); err != nil {
		t.Fatal(err)
	}

	var ids []string

	for i := range 5 {
		b.Publish("test.needsync", testEvent{fmt.Sprintf("e-%d", i)})
		msg := receive(t, sub1)
		ids = append(ids, msg.ID)
	}

	// Ring buffer of size 3 now holds ids[2], ids[3], ids[4].
	// ids[0] and ids[1] were evicted.
	// Subscribing since ids[0] (which is < ids[2]) must fail with ErrNeedSync.
	sub2 := registered(t, b, "c2")

	_, err := sub2.SubscribeSince(ids[0], "test.needsync")
	if !errors.Is(err, broker.ErrNeedSync) {
		t.Fatalf("SubscribeSince(ids[0]) err = %v, want ErrNeedSync", err)
	}

	// Subscribing since ids[2] (oldest retained) should succeed and replay ids[3] and ids[4].
	sub3 := registered(t, b, "c3")

	_, err = sub3.SubscribeSince(ids[2], "test.needsync")
	if err != nil {
		t.Fatalf("SubscribeSince(ids[2]) err = %v, want nil", err)
	}

	msg3 := receive(t, sub3)
	if msg3.ID != ids[3] {
		t.Errorf("got %q, want ids[3] (%q)", msg3.ID, ids[3])
	}

	msg4 := receive(t, sub3)
	if msg4.ID != ids[4] {
		t.Errorf("got %q, want ids[4] (%q)", msg4.ID, ids[4])
	}
	assertNothing(t, sub3)
}

func TestSubscribeSinceInvalidCursor(t *testing.T) {
	b := broker.New()
	sub := registered(t, b, "c1")

	for _, invalid := range []string{
		"not-a-uuid",
		"00000000-0000-4000-8000-000000000000", // v4
		"0192e4c0-0000-7000-8000-00000000000G", // non-hex
		strings.ToUpper(uuid.NewString()),      // uppercase
	} {
		_, err := sub.SubscribeSince(invalid, "test.invalid")
		if !errors.Is(err, broker.ErrInvalidCursor) {
			t.Errorf("SubscribeSince(%q) err = %v, want ErrInvalidCursor", invalid, err)
		}
	}
}

func TestWithTopicBufferSizeAndDeleteTopic(t *testing.T) {
	b := broker.New(broker.WithTopicBufferSize(func(topic string) int {
		if topic == "special" {
			return 2
		}

		return -1 // fallback to DefaultRingSize
	}))

	sub := registered(t, b, "c1")
	if _, err := sub.Subscribe("special"); err != nil {
		t.Fatal(err)
	}

	var ids []string

	for i := range 3 {
		b.Publish("special", testEvent{fmt.Sprintf("e-%d", i)})
		msg := receive(t, sub)
		ids = append(ids, msg.ID)
	}

	// ids[0] was evicted because cap=2
	sub2 := registered(t, b, "c2")

	_, err := sub2.SubscribeSince(ids[0], "special")
	if !errors.Is(err, broker.ErrNeedSync) {
		t.Fatalf("expected ErrNeedSync for evicted cursor, got %v", err)
	}

	// DeleteTopic
	b.DeleteTopic("special")

	// After DeleteTopic, b.rings["special"] is gone, so SubscribeSince does not see evicted buffer
	sub3 := registered(t, b, "c3")
	if _, err := sub3.SubscribeSince(ids[0], "special"); err != nil {
		t.Fatalf("SubscribeSince after DeleteTopic error: %v", err)
	}
}

func TestResumeMultiTopicReplay(t *testing.T) {
	b := broker.New()

	initial := registered(t, b, "initial")
	if _, err := initial.Subscribe("a"); err != nil {
		t.Fatal(err)
	}

	b.Publish("a", testEvent{"cursor"})

	cursor := receive(t, initial).ID
	initial.Close()

	for i, topic := range []string{"a", "b", "a", "b"} {
		b.Publish(topic, testEvent{fmt.Sprint(i)})
	}
	for i := 0; i < 4; i += 2 {
		sub := registered(t, b, "client")
		if _, err := sub.SubscribeSince(cursor, "a", "b"); err != nil {
			t.Fatal(err)
		}

		for j := range 2 {
			msg := receive(t, sub)
			if msg.Event.EventType() != fmt.Sprint(i+j) {
				t.Fatalf("unexpected replay message: %+v", msg)
			}
			cursor = msg.ID
		}
		b.Remove(sub)
	}
}

type sizedEvent struct {
	name  string
	bytes int
}

func (e sizedEvent) EventType() string { return e.name }

type payloadEvent struct {
	kind string
	body string
}

func (e payloadEvent) EventType() string { return e.kind }

type blobEvent struct {
	kind string
	diff string
}

func (e blobEvent) EventType() string { return e.kind }

func init() {
	broker.RegisterSizer[sizedEvent](nil) // nil sizer must be ignored safely
	broker.RegisterSizer(func(e sizedEvent) int {
		return e.bytes
	})
	broker.RegisterSizer(func(e payloadEvent) int {
		return 128 + len(e.kind) + len(e.body)
	})
	broker.RegisterSizer(func(e blobEvent) int {
		return 128 + len(e.kind) + len(e.diff)
	})
}

func TestTopicByteCapEvictsBeforeRingSize(t *testing.T) {
	b := broker.New()

	sub := registered(t, b, "live")
	if _, err := sub.Subscribe("sessions.stream"); err != nil {
		t.Fatal(err)
	}

	// Each payload is ~1 MiB, so 5 messages (~5 MiB) exceed the 4 MiB per-topic
	// byte cap well before DefaultRingSize (128).
	chunkPayload := strings.Repeat("a", 1<<20)

	var ids []string

	for i := range 3 {
		ev := payloadEvent{
			kind: fmt.Sprintf("entry-%d", i),
			body: chunkPayload,
		}
		b.Publish("sessions.stream", ev)
		ids = append(ids, receive(t, sub).ID)
	}

	for i := range 2 {
		ev := payloadEvent{
			kind: fmt.Sprintf("chunk-%d", i),
			body: chunkPayload,
		}
		b.Publish("sessions.stream", ev)
		ids = append(ids, receive(t, sub).ID)
	}

	// Oldest messages (ids[0], ids[1]) were evicted by the 4 MiB cap; ids[2..4] remain.
	stale := registered(t, b, "stale")
	if _, err := stale.SubscribeSince(ids[0], "sessions.stream"); !errors.Is(err, broker.ErrNeedSync) {
		t.Fatalf("SubscribeSince(ids[0]) err = %v, want ErrNeedSync", err)
	}

	recent := registered(t, b, "recent")
	if _, err := recent.SubscribeSince(ids[2], "sessions.stream"); err != nil {
		t.Fatalf("SubscribeSince(ids[2]) err = %v, want nil", err)
	}

	for _, wantID := range ids[3:] {
		got := receive(t, recent)
		if got.ID != wantID {
			t.Fatalf("replayed ID = %q, want %q", got.ID, wantID)
		}
	}

	assertNothing(t, recent)
}

func TestOversizedEventDeliveredLiveNotRetainedAndSweptSafely(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		b := broker.New(broker.WithIdleTTL(time.Minute))

		sub := registered(t, b, "live")
		if _, err := sub.Subscribe("sessions.stream"); err != nil {
			t.Fatal(err)
		}

		b.Publish("sessions.stream", payloadEvent{
			kind: "entry_added",
			body: "before oversized",
		})
		smallID := receive(t, sub).ID

		// Exceed 4 MiB in a single event.
		oversized := payloadEvent{
			kind: "entry_added",
			body: strings.Repeat("x", (4<<20)+1024),
		}
		b.Publish("sessions.stream", oversized)

		gotOversized := receive(t, sub)
		if gotOversized.Event.EventType() != "entry_added" {
			t.Fatalf("live oversized event type = %q, want %q", gotOversized.Event.EventType(), "entry_added")
		}

		// Older cursor before the oversized event must fail with ErrNeedSync.
		stale := registered(t, b, "stale")
		if _, err := stale.SubscribeSince(smallID, "sessions.stream"); !errors.Is(err, broker.ErrNeedSync) {
			t.Fatalf("SubscribeSince(smallID) err = %v, want ErrNeedSync", err)
		}

		// Client that already received the oversized event (since == latestID) is caught up.
		caughtUp := registered(t, b, "caught-up")
		if _, err := caughtUp.SubscribeSince(gotOversized.ID, "sessions.stream"); err != nil {
			t.Fatalf("SubscribeSince(latestID) err = %v, want nil", err)
		}

		assertNothing(t, caughtUp)

		// Drop all subscribers and let idle sweep reclaim the emptied ring (count == 0).
		sub.Close()
		caughtUp.Close()
		synctest.Sleep(2 * time.Minute)

		// Trigger sweep via Publish on another topic; must not panic on count == 0.
		b.Publish("sessions.other", sizedEvent{name: "ping", bytes: 256})

		afterSweepStale := registered(t, b, "after-sweep-stale")
		if _, err := afterSweepStale.SubscribeSince(smallID, "sessions.stream"); !errors.Is(err, broker.ErrNeedSync) {
			t.Fatalf("SubscribeSince(smallID) after sweep err = %v, want ErrNeedSync", err)
		}

		afterSweepLatest := registered(t, b, "after-sweep-latest")
		if _, err := afterSweepLatest.SubscribeSince(gotOversized.ID, "sessions.stream"); err != nil {
			t.Fatalf("SubscribeSince(latestID) after sweep err = %v, want nil", err)
		}
	})
}

func TestByteCapEstimationVariants(t *testing.T) {
	b := broker.New()

	sub := registered(t, b, "live")
	if _, err := sub.Subscribe("t.variants"); err != nil {
		t.Fatal(err)
	}

	// Custom registered sizer at 2 MiB: two fit, third evicts first.
	b.Publish("t.variants", sizedEvent{name: "first", bytes: 2 << 20})
	id1 := receive(t, sub).ID

	b.Publish("t.variants", sizedEvent{name: "second", bytes: 2 << 20})
	id2 := receive(t, sub).ID

	// Both id1 and id2 fit within 4 MiB, so subscribing since id1 replays id2.
	checkFit := registered(t, b, "fit")
	if _, err := checkFit.SubscribeSince(id1, "t.variants"); err != nil {
		t.Fatalf("SubscribeSince(id1) before eviction err = %v, want nil", err)
	}

	if got := receive(t, checkFit); got.ID != id2 {
		t.Fatalf("replayed ID = %q, want %q", got.ID, id2)
	}

	checkFit.Close()

	// Large blobEvent (~3 MiB) evicts id1 and id2.
	b.Publish("t.variants", blobEvent{
		kind: "permission_requested",
		diff: strings.Repeat("+", 3<<20),
	})
	id3 := receive(t, sub).ID

	stale := registered(t, b, "stale")
	if _, err := stale.SubscribeSince(id1, "t.variants"); !errors.Is(err, broker.ErrNeedSync) {
		t.Fatalf("SubscribeSince(id1) after diff eviction err = %v, want ErrNeedSync", err)
	}

	// Non-positive sizer return, unregistered event, and nil event fall back to baseline (128 bytes)
	// and fit alongside id3 (~3 MiB) without evicting id3.
	b.Publish("t.variants", sizedEvent{name: "non-positive", bytes: -1})
	_ = receive(t, sub)

	b.Publish("t.variants", testEvent{name: "unregistered"})
	_ = receive(t, sub)

	b.Publish("t.variants", nil)
	_ = receive(t, sub)

	stillRetained := registered(t, b, "still-retained")
	if _, err := stillRetained.SubscribeSince(id3, "t.variants"); err != nil {
		t.Fatalf("SubscribeSince(id3) after baseline events err = %v, want nil", err)
	}

	stillRetained.Close()

	// Large payloadEvent (~3 MiB) evicts id3.
	b.Publish("t.variants", payloadEvent{
		kind: "plan_review_requested",
		body: strings.Repeat("#", 3<<20),
	})
	id4 := receive(t, sub).ID

	stalePlan := registered(t, b, "stale-plan")
	if _, err := stalePlan.SubscribeSince(id3, "t.variants"); !errors.Is(err, broker.ErrNeedSync) {
		t.Fatalf("SubscribeSince(id3) after plan eviction err = %v, want ErrNeedSync", err)
	}

	caughtUp := registered(t, b, "caught-up")
	if _, err := caughtUp.SubscribeSince(id4, "t.variants"); err != nil {
		t.Fatalf("SubscribeSince(id4) err = %v, want nil", err)
	}

	assertNothing(t, caughtUp)
}
