package opcua

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/gopcua/opcua/ua"
	"opcua-ai-studio/internal/device"
)

func TestConnectionOperationClassifiesErrors(t *testing.T) {
	for _, tc := range []struct {
		err    error
		status device.Status
		code   string
	}{
		{context.Canceled, device.StatusCancelled, ""},
		{context.DeadlineExceeded, device.StatusTimeout, ""},
		{fmt.Errorf("session: %w", ua.StatusBadTimeout), device.StatusTimeout, "0x800A0000"},
		{errors.New("connection refused"), device.StatusConnectionError, ""},
	} {
		var events []device.Event
		c := &Client{options: Options{Observer: device.ObserverFunc(func(e device.Event) { events = append(events, e) })}}
		finish := c.connectionOperation("CONNECT", "start")
		finish("end", tc.err)
		if len(events) != 2 || events[1].Status != tc.status || events[1].Error != tc.err.Error() ||
			!strings.Contains(events[1].Detail, tc.code) {
			t.Fatalf("%v: %+v", tc.err, events)
		}
	}
}
