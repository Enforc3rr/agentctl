package model

import "testing"

func TestValidateRuntime(t *testing.T) {
	ok := []Runtime{
		{}, {Type: "none"}, {Type: "remote"}, {Type: "remote", Env: map[string]string{"A": "b"}}, {Type: "local", Handle: "123"}, {Type: "local", Handle: "123:456"},
		{Type: "docker", Handle: "abc123"}, {Type: "docker", Image: "nginx:1", Command: []string{"sh"}, Env: map[string]string{"A_1": "x"}},
	}
	bad := []Runtime{
		{Type: "weird"}, {Type: "remote", Image: "x"}, {Type: "remote", Command: []string{"sh"}}, {Type: "remote", Handle: "123"}, {Type: "local", Handle: "1"}, {Type: "local", Handle: "0"}, {Type: "local", Handle: "-5"},
		{Type: "local", Handle: "12:ab"}, {Type: "docker", Handle: "--privileged"}, {Type: "docker", Handle: "ABC"},
		{Type: "docker", Image: "-v"}, {Type: "docker", Image: "a b"},
		{Type: "local", Command: []string{"--x"}}, {Type: "local", Env: map[string]string{"A=B": "x"}},
	}
	for i, r := range ok {
		r := r
		if err := validateRuntime(&r); err != nil {
			t.Errorf("ok[%d]: %v", i, err)
		}
	}
	for i, r := range bad {
		r := r
		if err := validateRuntime(&r); err == nil {
			t.Errorf("bad[%d] %+v accepted", i, r)
		}
	}
}
