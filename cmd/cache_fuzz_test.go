package cmd

import (
	"strings"
	"testing"
	"time"
)

func FuzzCacheAge(f *testing.F) {
	for _, value := range []string{"30d", "0d", "-1h", "100000d", "106752d", "1.5h", "9223372036854775808ns"} {
		f.Add(value)
	}
	f.Fuzz(func(t *testing.T, value string) {
		age, err := cacheAge(value)
		if err != nil {
			if code, _ := classify(err); code != 2 {
				t.Fatalf("invalid age %q: exit %d", value, code)
			}
			return
		}
		if age <= 0 || strings.HasSuffix(value, "d") && age%(24*time.Hour) != 0 {
			t.Fatalf("unsafe pruning age %q: %v", value, age)
		}
		if again, err := cacheAge(age.String()); err != nil || again != age {
			t.Fatalf("age %q changed from %v to %v: %v", value, age, again, err)
		}
	})
}
