package driver

import "testing"

func TestBlockingLockIsTheTightest(t *testing.T) {
	locks := []Lock{
		{Scope: "/subscriptions/s", Name: "sub", Level: LevelReadOnly},
		{Scope: "/subscriptions/s/resourceGroups/rg", Name: "z", Level: LevelCanNotDelete},
		{Scope: "/subscriptions/s/resourceGroups/rg", Name: "a", Level: "cannotdelete"},
	}

	if l, ok := BlockingWrite(locks); !ok || l.Name != "sub" {
		t.Errorf("BlockingWrite = %v, %v, want the read-only lock", l, ok)
	}

	if l, ok := BlockingDelete(locks); !ok || l.Name != "a" {
		t.Errorf("BlockingDelete = %v, %v, want the first name at the longest scope", l, ok)
	}

	if l, ok := BlockingWrite(locks[1:]); ok {
		t.Errorf("BlockingWrite = %v, want none", l)
	}
}
