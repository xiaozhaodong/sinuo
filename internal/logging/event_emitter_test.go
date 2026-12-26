package logging

import (
	"context"
	"slices"
	"testing"
	"testing/synctest"
	"time"
)

func TestEventEmitterCloseDrainsTimerBeforeFinalBatch(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		emitter := NewEventEmitter()
		entered, resume := make(chan struct{}), make(chan struct{})
		received := make(chan string, 2)
		emitter.SetEmitFunc(func(_ string, data any) {
			for _, item := range data.([]LogEntry) {
				if item.Message == "timer" {
					close(entered)
					<-resume
				}
				_ = emitter.IsEnabled() // 回调不能持有发射器互斥锁。
				received <- item.Message
			}
		})
		emitter.Start(t.Context())
		emitter.Emit(LogEntry{Message: "timer"})
		<-entered
		emitter.Emit(LogEntry{Message: "final"})
		stopped := make(chan struct{})
		go func() {
			emitter.Close()
			close(stopped)
		}()
		synctest.Wait()
		select {
		case <-stopped:
			t.Error("已取出的定时批次尚未投递，Close 就返回了")
		default:
		}
		close(resume)
		<-stopped
		synctest.Wait()
		if got := []string{<-received, <-received}; !slices.Equal(got, []string{"timer", "final"}) {
			t.Errorf("投递顺序不正确 %v", got)
		}
	})
}

func TestEventEmitterEmitFlushInvokesCallbackOutsideLock(t *testing.T) {
	emitter := NewEventEmitter()
	emitter.batchSize = 1
	callbackDone := make(chan struct{})
	emitter.SetEmitFunc(func(name string, _ any) {
		if name != "log:batch" {
			t.Errorf("event name = %q, want log:batch", name)
		}
		_ = emitter.IsEnabled()
		close(callbackDone)
	})
	emitter.Start(context.Background())
	t.Cleanup(emitter.Stop)

	emitter.Emit(LogEntry{})
	select {
	case <-callbackDone:
	case <-time.After(time.Second):
		t.Fatal("event callback did not complete; callback may hold emitter lock")
	}
}

func TestEventEmitterStopFlushInvokesCallbackOutsideLock(t *testing.T) {
	emitter := NewEventEmitter()
	callbackDone := make(chan struct{})
	emitter.SetEmitFunc(func(name string, _ any) {
		if name != "log:batch" {
			t.Errorf("event name = %q, want log:batch", name)
		}
		_ = emitter.IsEnabled()
		close(callbackDone)
	})
	emitter.Start(context.Background())
	emitter.mu.Lock()
	emitter.ticker.Stop()
	emitter.mu.Unlock()

	emitter.Emit(LogEntry{})
	stopDone := make(chan struct{})
	go func() {
		emitter.Stop()
		close(stopDone)
	}()

	select {
	case <-callbackDone:
	case <-time.After(time.Second):
		t.Fatal("stop flush callback did not complete; callback may hold emitter lock")
	}
	select {
	case <-stopDone:
	case <-time.After(time.Second):
		t.Fatal("Stop did not complete")
	}
}
