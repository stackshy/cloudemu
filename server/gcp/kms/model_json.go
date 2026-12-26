package kms

import (
	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
	kmsdriver "github.com/stackshy/cloudemu/v2/services/kms/driver"
)

// statePendingGeneration is the one version state with no key material yet.
const statePendingGeneration = "PENDING_GENERATION"

func toKeyRingJSON(kr *kmsdriver.GCPKeyRing) keyRingJSON {
	return keyRingJSON{Name: kr.Name, CreateTime: gcprest.FormatTime(kr.CreateTime)}
}

func toCryptoKeyJSON(ck *kmsdriver.GCPCryptoKey) cryptoKeyJSON {
	out := cryptoKeyJSON{
		Name:                     ck.Name,
		Purpose:                  ck.Purpose,
		CreateTime:               gcprest.FormatTime(ck.CreateTime),
		NextRotationTime:         ck.NextRotationTime,
		RotationPeriod:           ck.RotationPeriod,
		Labels:                   ck.Labels,
		ImportOnly:               ck.ImportOnly,
		DestroyScheduledDuration: ck.DestroyScheduledDuration,
		CryptoKeyBackend:         ck.CryptoKeyBackend,
	}

	if ck.Algorithm != "" || ck.ProtectionLevel != "" {
		out.VersionTemplate = &versionTemplateOut{
			ProtectionLevel: ck.ProtectionLevel,
			Algorithm:       ck.Algorithm,
		}
	}

	if ck.Primary != nil {
		p := toVersionJSON(ck.Primary)
		out.Primary = &p
	}

	return out
}

func toVersionJSON(v *kmsdriver.GCPKeyVersion) versionJSON {
	out := versionJSON{
		Name:            v.Name,
		State:           v.State,
		ProtectionLevel: v.ProtectionLevel,
		Algorithm:       v.Algorithm,
		CreateTime:      gcprest.FormatTime(v.CreateTime),
	}

	// generateTime is present once key material exists; the emulator generates
	// synchronously, so it equals createTime for every non-pending version.
	if v.State != "" && v.State != statePendingGeneration {
		out.GenerateTime = out.CreateTime
	}

	if v.State == kmsdriver.GCPStateDestroyScheduled {
		out.DestroyTime = v.DestroyTime
	}

	if v.State == kmsdriver.GCPStateDestroyed {
		out.DestroyEventTime = v.DestroyEventTime
	}

	return out
}
