package window

import "testing"

func TestWindowDidCloseHandler(t *testing.T) {
	previous := DidCloseHandler
	t.Cleanup(func() { DidCloseHandler = previous })

	// The window package can be used without the application entry point.
	DidCloseHandler = nil
	WindowDidClose()

	// Once the application registers its handler, each native notification
	// must still reach it synchronously, preserving the existing lifecycle.
	notifications := make(chan struct{}, 1)
	DidCloseHandler = func() { notifications <- struct{}{} }
	WindowDidClose()
	select {
	case <-notifications:
	default:
		t.Fatal("window close was not forwarded to the application handler")
	}
}
