package kubernetes

import (
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
)

func TestEvictionDecision(t *testing.T) {
	secs := func(v int64) *int64 { return &v }
	ne := func(key string) corev1.Taint { return corev1.Taint{Key: key, Effect: corev1.TaintEffectNoExecute} }
	tl := func(key string, effect corev1.TaintEffect, s *int64) corev1.Toleration {
		return corev1.Toleration{Key: key, Operator: corev1.TolerationOpExists, Effect: effect, TolerationSeconds: s}
	}

	cases := []struct {
		name      string
		tols      []corev1.Toleration
		taints    []corev1.Taint
		immediate bool
		window    time.Duration // 0 = forever when !immediate
	}{
		{"no toleration", nil, []corev1.Taint{ne("a")}, true, 0},
		{"forever nil seconds", []corev1.Toleration{tl("a", "", nil)}, []corev1.Taint{ne("a")}, false, 0},
		{"seconds", []corev1.Toleration{tl("a", "NoExecute", secs(60))}, []corev1.Taint{ne("a")}, false, 60 * time.Second},
		{"zero is immediate", []corev1.Toleration{tl("a", "NoExecute", secs(0))}, []corev1.Taint{ne("a")}, true, 0},
		{"negative is immediate", []corev1.Toleration{tl("a", "NoExecute", secs(-5))}, []corev1.Taint{ne("a")}, true, 0},
		{"min across", []corev1.Toleration{tl("a", "", secs(90)), tl("b", "", secs(20))}, []corev1.Taint{ne("a"), ne("b")}, false, 20 * time.Second},
		{"one untolerated", []corev1.Toleration{tl("a", "", secs(90))}, []corev1.Taint{ne("a"), ne("b")}, true, 0},
		{"noschedule toleration ignored", []corev1.Toleration{tl("a", "NoSchedule", nil)}, []corev1.Taint{ne("a")}, true, 0},
		{"empty key exists tolerates all", []corev1.Toleration{{Operator: corev1.TolerationOpExists}}, []corev1.Taint{ne("a")}, false, 0},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			imm, win := evictionDecision(tc.tols, tc.taints)
			if imm != tc.immediate {
				t.Fatalf("immediate = %v, want %v", imm, tc.immediate)
			}

			if imm {
				return
			}

			if tc.window == 0 && win != nil || tc.window != 0 && (win == nil || *win != tc.window) {
				t.Fatalf("window = %v, want %v", win, tc.window)
			}
		})
	}
}
