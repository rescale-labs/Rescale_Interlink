package events

import (
	"testing"
	"time"
)

func TestEventBus_PublishSubscribe(t *testing.T) {
	bus := NewEventBus(10)
	defer bus.Close()

	// Subscribe to batch progress events
	ch := bus.Subscribe(EventBatchProgress)

	// Publish a batch progress event
	testEvent := &BatchProgressEvent{
		BaseEvent: BaseEvent{
			EventType: EventBatchProgress,
			Time:      time.Now(),
		},
		Label:    "test-batch",
		Progress: 0.5,
	}

	bus.Publish(testEvent)

	// Receive the event
	select {
	case received := <-ch:
		progress, ok := received.(*BatchProgressEvent)
		if !ok {
			t.Fatal("Expected BatchProgressEvent")
		}
		if progress.Label != "test-batch" {
			t.Errorf("Expected label 'test-batch', got '%s'", progress.Label)
		}
		if progress.Progress != 0.5 {
			t.Errorf("Expected progress 0.5, got %f", progress.Progress)
		}
	case <-time.After(100 * time.Millisecond):
		t.Fatal("Timeout waiting for event")
	}
}

func TestEventBus_MultipleSubscribers(t *testing.T) {
	bus := NewEventBus(10)
	defer bus.Close()

	// Create multiple subscribers
	ch1 := bus.Subscribe(EventLog)
	ch2 := bus.Subscribe(EventLog)

	// Publish a log event
	testEvent := &LogEvent{
		BaseEvent: BaseEvent{
			EventType: EventLog,
			Time:      time.Now(),
		},
		Level:   InfoLevel,
		Message: "Test log",
		Stage:   "test",
	}

	bus.Publish(testEvent)

	// Both subscribers should receive it
	received1 := false
	received2 := false

	select {
	case <-ch1:
		received1 = true
	case <-time.After(100 * time.Millisecond):
	}

	select {
	case <-ch2:
		received2 = true
	case <-time.After(100 * time.Millisecond):
	}

	if !received1 || !received2 {
		t.Error("Not all subscribers received the event")
	}
}

func TestEventBus_DifferentEventTypes(t *testing.T) {
	bus := NewEventBus(10)
	defer bus.Close()

	// Subscribe to different event types
	progressCh := bus.Subscribe(EventBatchProgress)
	logCh := bus.Subscribe(EventLog)

	// Publish progress event
	bus.Publish(&BatchProgressEvent{
		BaseEvent: BaseEvent{EventType: EventBatchProgress, Time: time.Now()},
		Label:     "test",
	})

	// Only progress subscriber should receive it
	select {
	case <-progressCh:
		// Expected
	case <-time.After(100 * time.Millisecond):
		t.Error("Progress subscriber didn't receive event")
	}

	// Log subscriber should not receive it
	select {
	case <-logCh:
		t.Error("Log subscriber received wrong event type")
	case <-time.After(50 * time.Millisecond):
		// Expected - timeout means no event
	}
}

func TestEventBus_SubscribeAll(t *testing.T) {
	bus := NewEventBus(10)
	defer bus.Close()

	// Subscribe to all events
	allCh := bus.SubscribeAll()

	// Publish different event types
	bus.Publish(&BatchProgressEvent{
		BaseEvent: BaseEvent{EventType: EventBatchProgress, Time: time.Now()},
	})

	bus.Publish(&LogEvent{
		BaseEvent: BaseEvent{EventType: EventLog, Time: time.Now()},
	})

	// Should receive both
	count := 0
	for i := 0; i < 2; i++ {
		select {
		case <-allCh:
			count++
		case <-time.After(100 * time.Millisecond):
			break
		}
	}

	if count != 2 {
		t.Errorf("Expected to receive 2 events, got %d", count)
	}
}

func TestEventBus_NonBlocking(t *testing.T) {
	bus := NewEventBus(2) // Small buffer
	defer bus.Close()

	ch := bus.Subscribe(EventBatchProgress)

	// Fill the buffer
	for i := 0; i < 10; i++ {
		bus.Publish(&BatchProgressEvent{
			BaseEvent: BaseEvent{EventType: EventBatchProgress, Time: time.Now()},
			Label:     "test",
		})
	}

	// Should not block - excess events are dropped
	// Test passes if we get here without deadlock

	// Drain some events
	count := 0
	for {
		select {
		case <-ch:
			count++
		case <-time.After(10 * time.Millisecond):
			goto done
		}
	}
done:

	if count == 0 {
		t.Error("Should have received at least some events")
	}
}

func TestEventBus_Close(t *testing.T) {
	bus := NewEventBus(10)

	ch := bus.Subscribe(EventBatchProgress)

	bus.Close()

	// Channel should be closed
	_, ok := <-ch
	if ok {
		t.Error("Channel should be closed after bus.Close()")
	}

	// Publishing after close should not panic
	bus.Publish(&BatchProgressEvent{
		BaseEvent: BaseEvent{EventType: EventBatchProgress, Time: time.Now()},
	})
}

func TestLogLevel_String(t *testing.T) {
	tests := []struct {
		level    LogLevel
		expected string
	}{
		{DebugLevel, "DEBUG"},
		{InfoLevel, "INFO"},
		{WarnLevel, "WARN"},
		{ErrorLevel, "ERROR"},
	}

	for _, tt := range tests {
		if got := tt.level.String(); got != tt.expected {
			t.Errorf("Level %d: expected %s, got %s", tt.level, tt.expected, got)
		}
	}
}

func TestPublishLog(t *testing.T) {
	bus := NewEventBus(10)
	defer bus.Close()

	logCh := bus.Subscribe(EventLog)
	bus.PublishLog(InfoLevel, "test message", "test-stage", "test-job", nil)

	select {
	case event := <-logCh:
		log, ok := event.(*LogEvent)
		if !ok {
			t.Fatal("Expected LogEvent")
		}
		if log.Message != "test message" {
			t.Errorf("Expected 'test message', got '%s'", log.Message)
		}
	case <-time.After(100 * time.Millisecond):
		t.Error("Timeout waiting for log event")
	}
}
