package shop

import "testing"

func TestCheckPassword(t *testing.T) {
	s, ok := CheckPassword(" Owner@Shanhai.example ", DemoPassword)
	if !ok || s.Name != "顾遥" || s.Exposed().Initials != "顾" {
		t.Errorf("demo account: %+v %v", s, ok)
	}
	for _, tc := range [][2]string{{DemoEmail, "wrong"}, {"nobody@shanhai.example", DemoPassword}, {"", ""}} {
		if _, ok := CheckPassword(tc[0], tc[1]); ok {
			t.Errorf("%q %q signed in", tc[0], tc[1])
		}
	}
}
