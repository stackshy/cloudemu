//go:build unix

package main

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"time"

	"github.com/oracle/oci-go-sdk/v65/common"
	"github.com/oracle/oci-go-sdk/v65/keymanagement"
	"github.com/oracle/oci-go-sdk/v65/logging"
	"github.com/oracle/oci-go-sdk/v65/loggingingestion"
	"github.com/oracle/oci-go-sdk/v65/loggingsearch"
	"github.com/oracle/oci-go-sdk/v65/nosql"
	"github.com/oracle/oci-go-sdk/v65/ons"
	"github.com/oracle/oci-go-sdk/v65/secrets"
	ocivault "github.com/oracle/oci-go-sdk/v65/vault"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/servetest"
)

// ociServicesRows are the round-trip rows of OCI Logging, NoSQL, Notifications
// and Vault. Each read keeps every field the SDK decoded.
func ociServicesRows() []servetest.Case {
	return []servetest.Case{
		{Name: "oci/logging/log", Create: ociLogCreate, Read: ociLogRead, Want: ociLogWant()},
		{Name: "oci/nosql/table", Create: ociTableCreate, Read: ociTableRead, Want: ociTableWant()},
		{Name: "oci/notifications/topic", Create: ociTopicCreate, Read: ociTopicRead, Want: ociTopicWant()},
		{Name: "oci/vault/secret", Create: ociSecretCreate, Read: ociSecretRead, Check: ociVaultCheckDecrypt, Want: ociSecretWant()},
	}
}

// ociClient builds a client with the SDK's own constructor and points it at
// the instance's OCI listener.
func ociClient[C any](
	inst *servetest.Instance, build func(common.ConfigurationProvider) (C, error), base func(*C) *common.BaseClient,
) (C, error) {
	cfg, err := ociProvider()
	if err != nil {
		var none C

		return none, err
	}

	c, err := build(cfg)
	base(&c).Host = inst.URL[servetest.OCI]

	return c, err
}

// ociGet adds the body model of one read to obs under prefix.
func ociGet(obs servetest.Observed, prefix string, model any, err error) error {
	if err != nil {
		return fmt.Errorf("%s: %w", prefix, notFound(err))
	}

	return observe(obs, prefix, model)
}

var errNotListed = errors.New("the created resource is not listed")

func ociLogging(inst *servetest.Instance) (logging.LoggingManagementClient, error) {
	return ociClient(inst, logging.NewLoggingManagementClientWithConfigurationProvider,
		func(c *logging.LoggingManagementClient) *common.BaseClient { return &c.BaseClient })
}

func ociLogCreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	c, err := ociLogging(e.Inst)
	if err != nil {
		return nil, err
	}

	if _, err = c.CreateLogGroup(ctx, logging.CreateLogGroupRequest{
		CreateLogGroupDetails: logging.CreateLogGroupDetails{
			CompartmentId: common.String(config.DefaultTenancyOCID), DisplayName: common.String("rt-log-group"),
			Description: common.String("round trip group"), FreeformTags: map[string]string{"env": "prod"},
		},
		RequestMetadata: ociNoRetry(),
	}); err != nil {
		return nil, err
	}

	// Both creates answer with a work request only, so the ids come from a list.
	groups, err := c.ListLogGroups(ctx, logging.ListLogGroupsRequest{
		CompartmentId: common.String(config.DefaultTenancyOCID), DisplayName: common.String("rt-log-group"), RequestMetadata: ociNoRetry(),
	})
	if err != nil {
		return nil, err
	}

	if len(groups.Items) != 1 {
		return nil, fmt.Errorf("%w: %d log groups", errNotListed, len(groups.Items))
	}

	group := groups.Items[0].Id

	if _, err = c.CreateLog(ctx, logging.CreateLogRequest{
		LogGroupId: group,
		CreateLogDetails: logging.CreateLogDetails{
			DisplayName: common.String("rt-log"), LogType: logging.CreateLogDetailsLogTypeCustom, IsEnabled: common.Bool(true),
			RetentionDuration: common.Int(60), FreeformTags: map[string]string{"kind": "log"},
		},
		RequestMetadata: ociNoRetry(),
	}); err != nil {
		return nil, err
	}

	logs, err := c.ListLogs(ctx, logging.ListLogsRequest{LogGroupId: group, RequestMetadata: ociNoRetry()})
	if err != nil {
		return nil, err
	}

	if len(logs.Items) != 1 {
		return nil, fmt.Errorf("%w: %d logs", errNotListed, len(logs.Items))
	}

	ref := servetest.Ref{"group": deref(group), "log": deref(logs.Items[0].Id)}

	return ref, ociPutLogs(ctx, e, ref["log"])
}

func ociPutLogs(ctx context.Context, e *servetest.Env, log string) error {
	c, err := ociClient(e.Inst, loggingingestion.NewLoggingClientWithConfigurationProvider,
		func(c *loggingingestion.LoggingClient) *common.BaseClient { return &c.BaseClient })
	if err != nil {
		return err
	}

	now := &common.SDKTime{Time: time.Now()}

	_, err = c.PutLogs(ctx, loggingingestion.PutLogsRequest{
		LogId: common.String(log),
		PutLogsDetails: loggingingestion.PutLogsDetails{
			Specversion: common.String("1.0"),
			LogEntryBatches: []loggingingestion.LogEntryBatch{{
				Source: common.String("rt-host"), Type: common.String("rt.app"), Defaultlogentrytime: now,
				Entries: []loggingingestion.LogEntry{{Id: common.String("entry-1"), Data: common.String("kept entry"), Time: now}},
			}},
		},
		RequestMetadata: ociNoRetry(),
	})

	return err
}

func ociLogWant() servetest.Observed {
	return servetest.Observed{
		"entries.0.logContent.data": `"kept entry"`,
		"group.description":         `"round trip group"`,
		"group.displayName":         `"rt-log-group"`,
		"group.freeformTags.env":    `"prod"`,
		"log.displayName":           `"rt-log"`,
		"log.freeformTags.kind":     `"log"`,
		"log.isEnabled":             `true`,
		"log.logType":               `"CUSTOM"`,
		"log.retentionDuration":     `60`,
	}
}

func ociLogRead(ctx context.Context, e *servetest.Env, r servetest.Ref) (servetest.Observed, error) {
	c, err := ociLogging(e.Inst)
	if err != nil {
		return nil, err
	}

	obs := servetest.Observed{}

	group, err := c.GetLogGroup(ctx, logging.GetLogGroupRequest{LogGroupId: common.String(r["group"]), RequestMetadata: ociNoRetry()})
	if err = ociGet(obs, "group", group.LogGroup, err); err != nil {
		return nil, err
	}

	log, err := c.GetLog(ctx, logging.GetLogRequest{
		LogGroupId: common.String(r["group"]), LogId: common.String(r["log"]), RequestMetadata: ociNoRetry(),
	})
	if err = ociGet(obs, "log", log.Log, err); err != nil {
		return nil, err
	}

	s, err := ociClient(e.Inst, loggingsearch.NewLogSearchClientWithConfigurationProvider,
		func(c *loggingsearch.LogSearchClient) *common.BaseClient { return &c.BaseClient })
	if err != nil {
		return nil, err
	}

	now := time.Now()
	found, err := s.SearchLogs(ctx, loggingsearch.SearchLogsRequest{
		SearchLogsDetails: loggingsearch.SearchLogsDetails{
			SearchQuery: common.String(fmt.Sprintf("search %q", config.DefaultTenancyOCID+"/"+r["group"]+"/"+r["log"])),
			TimeStart:   &common.SDKTime{Time: now.Add(-time.Hour)}, TimeEnd: &common.SDKTime{Time: now.Add(time.Hour)},
		},
		RequestMetadata: ociNoRetry(),
	})
	if err = ociGet(obs, "search", found.Summary, err); err != nil {
		return nil, err
	}

	for i, res := range found.Results {
		if err := observe(obs, fmt.Sprintf("entries.%d", i), *res.Data); err != nil {
			return nil, err
		}
	}

	return obs, nil
}

func ociNoSQL(inst *servetest.Instance) (nosql.NosqlClient, error) {
	return ociClient(inst, nosql.NewNosqlClientWithConfigurationProvider,
		func(c *nosql.NosqlClient) *common.BaseClient { return &c.BaseClient })
}

const ociRowTable = "rt_table"

func ociTableCreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	c, err := ociNoSQL(e.Inst)
	if err != nil {
		return nil, err
	}

	tenancy, table := common.String(config.DefaultTenancyOCID), common.String(ociRowTable)

	if _, err = c.CreateTable(ctx, nosql.CreateTableRequest{
		CreateTableDetails: nosql.CreateTableDetails{
			Name: table, CompartmentId: tenancy, IsAutoReclaimable: common.Bool(false), FreeformTags: map[string]string{"env": "prod"},
			DdlStatement: common.String("CREATE TABLE rt_table (id INTEGER, big LONG, name STRING, PRIMARY KEY(SHARD(id))) USING TTL 30 DAYS"),
			TableLimits: &nosql.TableLimits{
				MaxReadUnits: common.Int(11), MaxWriteUnits: common.Int(12), MaxStorageInGBs: common.Int(13),
				CapacityMode: nosql.TableLimitsCapacityModeProvisioned,
			},
		},
		RequestMetadata: ociNoRetry(),
	}); err != nil {
		return nil, err
	}

	if _, err = c.CreateIndex(ctx, nosql.CreateIndexRequest{
		TableNameOrId: table, CreateIndexDetails: nosql.CreateIndexDetails{
			Name: common.String("by_name"), CompartmentId: tenancy, Keys: []nosql.IndexKey{{ColumnName: common.String("name")}},
		},
		RequestMetadata: ociNoRetry(),
	}); err != nil {
		return nil, err
	}

	_, err = c.UpdateRow(ctx, nosql.UpdateRowRequest{
		TableNameOrId: table, UpdateRowDetails: nosql.UpdateRowDetails{
			CompartmentId: tenancy, Value: map[string]any{"id": 1, "big": int64(9007199254740993), "name": "kept"}, Ttl: common.Int(5),
		},
		RequestMetadata: ociNoRetry(),
	})

	return servetest.Ref{"table": ociRowTable}, err
}

func ociTableWant() servetest.Observed {
	return servetest.Observed{
		"index.keys.0.columnName":           `"name"`,
		"row.value.name":                    `"kept"`,
		"table.freeformTags.env":            `"prod"`,
		"table.schema.primaryKey.0":         `"id"`,
		"table.schema.ttl":                  `30`,
		"table.tableLimits.maxReadUnits":    `11`,
		"table.tableLimits.maxStorageInGBs": `13`,
	}
}

func ociTableRead(ctx context.Context, e *servetest.Env, r servetest.Ref) (servetest.Observed, error) {
	c, err := ociNoSQL(e.Inst)
	if err != nil {
		return nil, err
	}

	obs := servetest.Observed{}
	tenancy, table := common.String(config.DefaultTenancyOCID), common.String(r["table"])

	got, err := c.GetTable(ctx, nosql.GetTableRequest{TableNameOrId: table, CompartmentId: tenancy, RequestMetadata: ociNoRetry()})
	if err = ociGet(obs, "table", got.Table, err); err != nil {
		return nil, err
	}

	index, err := c.GetIndex(ctx, nosql.GetIndexRequest{
		TableNameOrId: table, IndexName: common.String("by_name"), CompartmentId: tenancy, RequestMetadata: ociNoRetry(),
	})
	if err = ociGet(obs, "index", index.Index, err); err != nil {
		return nil, err
	}

	row, err := c.GetRow(ctx, nosql.GetRowRequest{
		TableNameOrId: table, CompartmentId: tenancy, Key: []string{"id:1"}, RequestMetadata: ociNoRetry(),
	})

	return obs, ociGet(obs, "row", row.Row, err)
}

func ociTopics(inst *servetest.Instance) (ons.NotificationControlPlaneClient, error) {
	return ociClient(inst, ons.NewNotificationControlPlaneClientWithConfigurationProvider,
		func(c *ons.NotificationControlPlaneClient) *common.BaseClient { return &c.BaseClient })
}

func ociSubscriptions(inst *servetest.Instance) (ons.NotificationDataPlaneClient, error) {
	return ociClient(inst, ons.NewNotificationDataPlaneClientWithConfigurationProvider,
		func(c *ons.NotificationDataPlaneClient) *common.BaseClient { return &c.BaseClient })
}

func ociTopicCreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	topics, err := ociTopics(e.Inst)
	if err != nil {
		return nil, err
	}

	subs, err := ociSubscriptions(e.Inst)
	if err != nil {
		return nil, err
	}

	tenancy := common.String(config.DefaultTenancyOCID)

	topic, err := topics.CreateTopic(ctx, ons.CreateTopicRequest{
		CreateTopicDetails: ons.CreateTopicDetails{
			Name: common.String("rt-topic"), CompartmentId: tenancy, Description: common.String("round trip topic"),
			FreeformTags: map[string]string{"env": "prod"},
			DefinedTags:  map[string]map[string]interface{}{"ops": {"tier": "gold"}},
		},
		RequestMetadata: ociNoRetry(),
	})
	if err != nil {
		return nil, err
	}

	sub, err := subs.CreateSubscription(ctx, ons.CreateSubscriptionRequest{
		CreateSubscriptionDetails: ons.CreateSubscriptionDetails{
			TopicId: topic.TopicId, CompartmentId: tenancy, Protocol: common.String("EMAIL"), Endpoint: common.String("rt@example.com"),
			FreeformTags: map[string]string{"kind": "mail"},
			DefinedTags:  map[string]map[string]interface{}{"ops": {"tier": "mail"}},
		},
		RequestMetadata: ociNoRetry(),
	})
	if err != nil {
		return nil, err
	}

	_, err = subs.UpdateSubscription(ctx, ons.UpdateSubscriptionRequest{
		SubscriptionId: sub.Id,
		UpdateSubscriptionDetails: ons.UpdateSubscriptionDetails{DeliveryPolicy: &ons.DeliveryPolicy{
			BackoffRetryPolicy: &ons.BackoffRetryPolicy{
				MaxRetryDuration: common.Int(3600000), PolicyType: ons.BackoffRetryPolicyPolicyTypeExponential,
			},
		}},
		RequestMetadata: ociNoRetry(),
	})

	return servetest.Ref{"topic": deref(topic.TopicId), "subscription": deref(sub.Id)}, err
}

func ociTopicWant() servetest.Observed {
	return servetest.Observed{
		"subscription.definedTags.ops.tier": `"mail"`,
		"subscription.endpoint":             `"rt@example.com"`,
		"subscription.freeformTags.kind":    `"mail"`,
		"subscription.lifecycleState":       `"PENDING"`,
		"subscription.protocol":             `"EMAIL"`,
		"topic.definedTags.ops.tier":        `"gold"`,
		"topic.description":                 `"round trip topic"`,
		"topic.freeformTags.env":            `"prod"`,
	}
}

func ociTopicRead(ctx context.Context, e *servetest.Env, r servetest.Ref) (servetest.Observed, error) {
	topics, err := ociTopics(e.Inst)
	if err != nil {
		return nil, err
	}

	subs, err := ociSubscriptions(e.Inst)
	if err != nil {
		return nil, err
	}

	obs := servetest.Observed{}

	topic, err := topics.GetTopic(ctx, ons.GetTopicRequest{TopicId: common.String(r["topic"]), RequestMetadata: ociNoRetry()})
	if err = ociGet(obs, "topic", topic.NotificationTopic, err); err != nil {
		return nil, err
	}

	sub, err := subs.GetSubscription(ctx, ons.GetSubscriptionRequest{
		SubscriptionId: common.String(r["subscription"]), RequestMetadata: ociNoRetry(),
	})

	return obs, ociGet(obs, "subscription", sub.Subscription, err)
}

func ociKMSVaults(inst *servetest.Instance) (keymanagement.KmsVaultClient, error) {
	return ociClient(inst, keymanagement.NewKmsVaultClientWithConfigurationProvider,
		func(c *keymanagement.KmsVaultClient) *common.BaseClient { return &c.BaseClient })
}

// ociKeys is the client of a vault's management endpoint, which the OCI
// listener serves too.
func ociKeys(inst *servetest.Instance) (keymanagement.KmsManagementClient, error) {
	cfg, err := ociProvider()
	if err != nil {
		return keymanagement.KmsManagementClient{}, err
	}

	return keymanagement.NewKmsManagementClientWithConfigurationProvider(cfg, inst.URL[servetest.OCI])
}

func ociCrypto(inst *servetest.Instance) (keymanagement.KmsCryptoClient, error) {
	cfg, err := ociProvider()
	if err != nil {
		return keymanagement.KmsCryptoClient{}, err
	}

	return keymanagement.NewKmsCryptoClientWithConfigurationProvider(cfg, inst.URL[servetest.OCI])
}

func ociSecretClient(inst *servetest.Instance) (ocivault.VaultsClient, error) {
	return ociClient(inst, ocivault.NewVaultsClientWithConfigurationProvider,
		func(c *ocivault.VaultsClient) *common.BaseClient { return &c.BaseClient })
}

const ociRowPlaintext = "a2VwdCBwbGFpbnRleHQ=" // base64 of "kept plaintext"

func ociSecretCreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	vaults, err := ociKMSVaults(e.Inst)
	if err != nil {
		return nil, err
	}

	v, err := vaults.CreateVault(ctx, keymanagement.CreateVaultRequest{
		CreateVaultDetails: keymanagement.CreateVaultDetails{
			CompartmentId: common.String(config.DefaultTenancyOCID), DisplayName: common.String("rt-vault"),
			VaultType: keymanagement.CreateVaultDetailsVaultTypeDefault, FreeformTags: map[string]string{"env": "prod"},
		},
		RequestMetadata: ociNoRetry(),
	})
	if err != nil {
		return nil, err
	}

	key, cipher, err := ociKeyCreate(ctx, e, v.Vault)
	if err != nil {
		return nil, err
	}

	c, err := ociSecretClient(e.Inst)
	if err != nil {
		return nil, err
	}

	content := func(s string) ocivault.Base64SecretContentDetails {
		return ocivault.Base64SecretContentDetails{Content: common.String(base64.StdEncoding.EncodeToString([]byte(s)))}
	}

	s, err := c.CreateSecret(ctx, ocivault.CreateSecretRequest{
		CreateSecretDetails: ocivault.CreateSecretDetails{
			CompartmentId: common.String(config.DefaultTenancyOCID), VaultId: v.Id, KeyId: common.String(key),
			SecretName: common.String("rt-secret"), Description: common.String("round trip secret"), SecretContent: content("first"),
			FreeformTags: map[string]string{"kind": "secret"},
		},
		RequestMetadata: ociNoRetry(),
	})
	if err != nil {
		return nil, err
	}

	_, err = c.UpdateSecret(ctx, ocivault.UpdateSecretRequest{
		SecretId: s.Id, UpdateSecretDetails: ocivault.UpdateSecretDetails{SecretContent: content("second")}, RequestMetadata: ociNoRetry(),
	})

	return servetest.Ref{"vault": deref(v.Id), "key": key, "secret": deref(s.Id), "cipher": cipher}, err
}

// ociKeyCreate creates a key with two versions in vault v and encrypts
// ociRowPlaintext with it.
func ociKeyCreate(ctx context.Context, e *servetest.Env, v keymanagement.Vault) (key, cipher string, err error) {
	keys, err := ociKeys(e.Inst)
	if err != nil {
		return "", "", err
	}

	// Key requests name their vault through the endpoint's host label.
	keys.Host = deref(v.ManagementEndpoint)

	k, err := keys.CreateKey(ctx, keymanagement.CreateKeyRequest{
		CreateKeyDetails: keymanagement.CreateKeyDetails{
			CompartmentId: common.String(config.DefaultTenancyOCID), DisplayName: common.String("rt-key"),
			KeyShape:       &keymanagement.KeyShape{Algorithm: keymanagement.KeyShapeAlgorithmAes, Length: common.Int(32)},
			ProtectionMode: keymanagement.CreateKeyDetailsProtectionModeSoftware, FreeformTags: map[string]string{"kind": "key"},
		},
		RequestMetadata: ociNoRetry(),
	})
	if err != nil {
		return "", "", err
	}

	crypto, err := ociCrypto(e.Inst)
	if err != nil {
		return "", "", err
	}

	enc, err := crypto.Encrypt(ctx, keymanagement.EncryptRequest{
		EncryptDataDetails: keymanagement.EncryptDataDetails{KeyId: k.Id, Plaintext: common.String(ociRowPlaintext)},
		RequestMetadata:    ociNoRetry(),
	})
	if err != nil {
		return "", "", err
	}

	_, err = keys.CreateKeyVersion(ctx, keymanagement.CreateKeyVersionRequest{KeyId: k.Id, RequestMetadata: ociNoRetry()})

	return deref(k.Id), deref(enc.Ciphertext), err
}

func ociSecretWant() servetest.Observed {
	return servetest.Observed{
		"current.secretBundleContent.content":  `"c2Vjb25k"`,
		"current.versionNumber":                `2`,
		"key.freeformTags.kind":                `"key"`,
		"key.keyShape.length":                  `32`,
		"key.protectionMode":                   `"SOFTWARE"`,
		"previous.secretBundleContent.content": `"Zmlyc3Q="`,
		"previous.versionNumber":               `1`,
		"secret.description":                   `"round trip secret"`,
		"secret.freeformTags.kind":             `"secret"`,
		"vault.displayName":                    `"rt-vault"`,
		"vault.freeformTags.env":               `"prod"`,
	}
}

func ociSecretRead(ctx context.Context, e *servetest.Env, r servetest.Ref) (servetest.Observed, error) {
	obs := servetest.Observed{}

	if err := ociVaultRead(ctx, e, r, obs); err != nil {
		return nil, err
	}

	c, err := ociSecretClient(e.Inst)
	if err != nil {
		return nil, err
	}

	s, err := c.GetSecret(ctx, ocivault.GetSecretRequest{SecretId: common.String(r["secret"]), RequestMetadata: ociNoRetry()})
	if err = ociGet(obs, "secret", s.Secret, err); err != nil {
		return nil, err
	}

	bundles, err := ociClient(e.Inst, secrets.NewSecretsClientWithConfigurationProvider,
		func(c *secrets.SecretsClient) *common.BaseClient { return &c.BaseClient })
	if err != nil {
		return nil, err
	}

	for prefix, stage := range map[string]secrets.GetSecretBundleStageEnum{
		"current": secrets.GetSecretBundleStageCurrent, "previous": secrets.GetSecretBundleStagePrevious,
	} {
		b, err := bundles.GetSecretBundle(ctx, secrets.GetSecretBundleRequest{
			SecretId: common.String(r["secret"]), Stage: stage, RequestMetadata: ociNoRetry(),
		})
		if err = ociGet(obs, prefix, b.SecretBundle, err); err != nil {
			return nil, err
		}
	}

	return obs, nil
}

func ociVaultRead(ctx context.Context, e *servetest.Env, r servetest.Ref, obs servetest.Observed) error {
	vaults, err := ociKMSVaults(e.Inst)
	if err != nil {
		return err
	}

	v, err := vaults.GetVault(ctx, keymanagement.GetVaultRequest{VaultId: common.String(r["vault"]), RequestMetadata: ociNoRetry()})
	if err = ociGet(obs, "vault", v.Vault, err); err != nil {
		return err
	}

	keys, err := ociKeys(e.Inst)
	if err != nil {
		return err
	}

	k, err := keys.GetKey(ctx, keymanagement.GetKeyRequest{KeyId: common.String(r["key"]), RequestMetadata: ociNoRetry()})
	if err = ociGet(obs, "key", k.Key, err); err != nil {
		return err
	}

	versions, err := keys.ListKeyVersions(ctx, keymanagement.ListKeyVersionsRequest{
		KeyId: common.String(r["key"]), RequestMetadata: ociNoRetry(),
	})

	return ociGet(obs, "keyVersions", versions.Items, err)
}

// ociVaultCheckDecrypt decrypts what the first key version encrypted before
// the round trip: the key material must have survived.
func ociVaultCheckDecrypt(ctx context.Context, e *servetest.Env, r servetest.Ref) error {
	c, err := ociCrypto(e.Inst)
	if err != nil {
		return err
	}

	out, err := c.Decrypt(ctx, keymanagement.DecryptRequest{
		DecryptDataDetails: keymanagement.DecryptDataDetails{KeyId: common.String(r["key"]), Ciphertext: common.String(r["cipher"])},
		RequestMetadata:    ociNoRetry(),
	})
	if err != nil {
		return err
	}

	if got := deref(out.Plaintext); got != ociRowPlaintext {
		return fmt.Errorf("%w: decrypted %q, want %q", errMismatch, got, ociRowPlaintext)
	}

	return nil
}
