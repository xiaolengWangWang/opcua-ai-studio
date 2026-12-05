package service

import "testing"

func TestReconnectNamespaceIdentity(t *testing.T) {
	for _, tc := range []struct {
		old, next []string
		want bool
	}{
		{[]string{"base", "A", "B"}, []string{"base", "A", "B"}, true},
		{[]string{"base", "A", "B"}, []string{"base", "B", "A"}, false},
		{nil, nil, false},
		{[]string{"base", "A"}, nil, false},
	} {
		if got := sameNamespaces(tc.old, tc.next); got != tc.want {
			t.Fatalf("sameNamespaces(%v, %v) = %v, want %v", tc.old, tc.next, got, tc.want)
		}
	}
}
