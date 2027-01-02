package legacy

import "testing"

func TestShouldReportControllerMismatch(t *testing.T) {
	tests := []struct {
		name                 string
		embedded             bool
		mode                 string
		managedRunning       bool
		controllerResponding bool
		want                 bool
	}{
		{name: "embedded android controller is not external", embedded: true, mode: "managed", controllerResponding: true, want: false},
		{name: "external process responds while managed process is absent", mode: "managed", controllerResponding: true, want: true},
		{name: "managed process running", mode: "managed", managedRunning: true, controllerResponding: true, want: false},
		{name: "controller unavailable", mode: "managed", want: false},
		{name: "external mode", mode: "external", controllerResponding: true, want: false},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got := shouldReportControllerMismatch(test.embedded, test.mode, test.managedRunning, test.controllerResponding)
			if got != test.want {
				t.Fatalf("shouldReportControllerMismatch() = %t, want %t", got, test.want)
			}
		})
	}
}
