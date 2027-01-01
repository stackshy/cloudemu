package librarytest

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/database/driver"
)

func TestDatabaseLifecycle(t *testing.T) {
	ctx := context.Background()
	p := cloudemu.NewAWS()

	// Create table
	if err := p.DynamoDB.CreateTable(ctx, driver.TableConfig{
		Name: "users", PartitionKey: "pk", SortKey: "sk",
	}); err != nil {
		t.Fatal(err)
	}

	// Put items
	items := []map[string]interface{}{
		{"pk": "user1", "sk": "profile", "name": "Alice"},
		{"pk": "user1", "sk": "settings", "theme": "dark"},
		{"pk": "user2", "sk": "profile", "name": "Bob"},
	}
	for _, item := range items {
		if err := p.DynamoDB.PutItem(ctx, "users", item); err != nil {
			t.Fatal(err)
		}
	}

	// Get item
	item, err := p.DynamoDB.GetItem(ctx, "users", map[string]interface{}{"pk": "user1", "sk": "profile"})
	if err != nil {
		t.Fatal(err)
	}
	if item["name"] != "Alice" {
		t.Errorf("expected Alice, got %v", item["name"])
	}

	// Query by key condition
	result, err := p.DynamoDB.Query(ctx, driver.QueryInput{
		Table: "users",
		KeyCondition: driver.KeyCondition{
			PartitionKey: "pk", PartitionVal: "user1",
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if result.Count != 2 {
		t.Errorf("expected 2 items for user1, got %d", result.Count)
	}

	// Scan with filter
	scanResult, err := p.DynamoDB.Scan(ctx, driver.ScanInput{
		Table: "users",
		Filters: []driver.ScanFilter{
			{Field: "name", Op: "=", Value: "Bob"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if scanResult.Count != 1 {
		t.Errorf("expected 1 item matching Bob, got %d", scanResult.Count)
	}

	// Batch operations
	batchItems := []map[string]interface{}{
		{"pk": "user3", "sk": "profile", "name": "Charlie"},
		{"pk": "user4", "sk": "profile", "name": "Diana"},
	}
	if err := p.DynamoDB.BatchPutItems(ctx, "users", batchItems); err != nil {
		t.Fatal(err)
	}
	batchResults, err := p.DynamoDB.BatchGetItems(ctx, "users", []map[string]interface{}{
		{"pk": "user3", "sk": "profile"},
		{"pk": "user4", "sk": "profile"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(batchResults) != 2 {
		t.Errorf("expected 2 batch results, got %d", len(batchResults))
	}
}

// New Tests: Fixing 6 gaps to make CloudEmu behave like real cloud
func TestScanMissingOperators(t *testing.T) {
	ctx := context.Background()
	p := cloudemu.NewAWS()

	if err := p.DynamoDB.CreateTable(ctx, driver.TableConfig{
		Name: "products", PartitionKey: "pk", SortKey: "sk",
	}); err != nil {
		t.Fatal(err)
	}

	items := []map[string]interface{}{
		{"pk": "cat1", "sk": "item1", "price": 5, "name": "alpha-one"},
		{"pk": "cat1", "sk": "item2", "price": 10, "name": "alpha-two"},
		{"pk": "cat1", "sk": "item3", "price": 15, "name": "beta-one"},
		{"pk": "cat1", "sk": "item4", "price": 20, "name": "beta-two"},
	}
	for _, item := range items {
		if err := p.DynamoDB.PutItem(ctx, "products", item); err != nil {
			t.Fatal(err)
		}
	}

	// Test <= operator
	result, err := p.DynamoDB.Scan(ctx, driver.ScanInput{
		Table:   "products",
		Filters: []driver.ScanFilter{{Field: "price", Op: "<=", Value: 10}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if result.Count != 2 {
		t.Errorf("<= filter: expected 2 items, got %d", result.Count)
	}

	// Test >= operator
	result, err = p.DynamoDB.Scan(ctx, driver.ScanInput{
		Table:   "products",
		Filters: []driver.ScanFilter{{Field: "price", Op: ">=", Value: 15}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if result.Count != 2 {
		t.Errorf(">= filter: expected 2 items, got %d", result.Count)
	}

	// Test BEGINS_WITH operator
	result, err = p.DynamoDB.Scan(ctx, driver.ScanInput{
		Table:   "products",
		Filters: []driver.ScanFilter{{Field: "name", Op: "BEGINS_WITH", Value: "alpha"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if result.Count != 2 {
		t.Errorf("BEGINS_WITH filter: expected 2 items, got %d", result.Count)
	}
}

func TestNumericComparison(t *testing.T) {
	ctx := context.Background()
	p := cloudemu.NewAWS()

	if err := p.DynamoDB.CreateTable(ctx, driver.TableConfig{
		Name: "numbers", PartitionKey: "pk", SortKey: "sk",
	}); err != nil {
		t.Fatal(err)
	}

	// Insert items with numeric values that would sort wrong as strings
	// String sort: "10" < "9" (wrong), Numeric sort: 10 > 9 (correct)
	items := []map[string]interface{}{
		{"pk": "g1", "sk": "a", "val": 1},
		{"pk": "g1", "sk": "b", "val": 5},
		{"pk": "g1", "sk": "c", "val": 9},
		{"pk": "g1", "sk": "d", "val": 10},
		{"pk": "g1", "sk": "e", "val": 20},
	}
	for _, item := range items {
		if err := p.DynamoDB.PutItem(ctx, "numbers", item); err != nil {
			t.Fatal(err)
		}
	}

	// Scan: val > 9 should return items with val=10 and val=20
	result, err := p.DynamoDB.Scan(ctx, driver.ScanInput{
		Table:   "numbers",
		Filters: []driver.ScanFilter{{Field: "val", Op: ">", Value: 9}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if result.Count != 2 {
		t.Errorf("numeric > filter: expected 2 items (10, 20), got %d", result.Count)
	}

	// Scan: val < 10 should return items with val=1, 5, 9
	result, err = p.DynamoDB.Scan(ctx, driver.ScanInput{
		Table:   "numbers",
		Filters: []driver.ScanFilter{{Field: "val", Op: "<", Value: 10}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if result.Count != 3 {
		t.Errorf("numeric < filter: expected 3 items (1, 5, 9), got %d", result.Count)
	}
}

// Database Enhancement Tests
func TestDatabaseTTL(t *testing.T) {
	ctx := context.Background()
	clk := config.NewFakeClock(time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC))
	awsP := cloudemu.NewAWS(config.WithClock(clk))
	azureP := cloudemu.NewAzure(config.WithClock(clk))
	gcpP := cloudemu.NewGCP(config.WithClock(clk))

	providers := []struct {
		name string
		d    driver.Database
		pk   string
	}{
		{"AWS", awsP.DynamoDB, "pk"},
		{"Azure", azureP.CosmosDB, "pk"},
		{"GCP", gcpP.Firestore, "pk"},
	}

	for _, p := range providers {
		t.Run(p.name, func(t *testing.T) {
			err := p.d.CreateTable(ctx, driver.TableConfig{
				Name:         "ttl-table",
				PartitionKey: p.pk,
			})
			if err != nil {
				t.Fatalf("CreateTable: %v", err)
			}

			// Enable TTL
			err = p.d.UpdateTTL(ctx, "ttl-table", driver.TTLConfig{
				Enabled:       true,
				AttributeName: "expiresAt",
			})
			if err != nil {
				t.Fatalf("UpdateTTL: %v", err)
			}

			ttlConfig, err := p.d.DescribeTTL(ctx, "ttl-table")
			if err != nil {
				t.Fatalf("DescribeTTL: %v", err)
			}
			if !ttlConfig.Enabled {
				t.Errorf("expected TTL enabled")
			}
			if ttlConfig.AttributeName != "expiresAt" {
				t.Errorf("expected TTL attribute expiresAt, got %s", ttlConfig.AttributeName)
			}

			// Put items with TTL (epoch seconds)
			ttlTime := clk.Now().Add(1 * time.Hour).Unix()
			err = p.d.PutItem(ctx, "ttl-table", map[string]any{
				p.pk:        "item-1",
				"expiresAt": ttlTime,
				"data":      "should expire",
			})
			if err != nil {
				t.Fatalf("PutItem: %v", err)
			}

			// Item should be visible before TTL
			item, err := p.d.GetItem(ctx, "ttl-table", map[string]any{p.pk: "item-1"})
			if err != nil {
				t.Fatalf("GetItem before TTL: %v", err)
			}
			if item == nil {
				t.Fatalf("expected item before TTL expiry")
			}

			// Advance past TTL
			clk.Advance(2 * time.Hour)

			_, err = p.d.GetItem(ctx, "ttl-table", map[string]any{p.pk: "item-1"})
			if err == nil {
				t.Errorf("expected error or nil for expired item")
			}
		})
	}
}

func TestDatabaseStreams(t *testing.T) {
	ctx := context.Background()
	awsP := cloudemu.NewAWS()
	azureP := cloudemu.NewAzure()
	gcpP := cloudemu.NewGCP()

	providers := []struct {
		name string
		d    driver.Database
		pk   string
	}{
		{"AWS", awsP.DynamoDB, "pk"},
		{"Azure", azureP.CosmosDB, "pk"},
		{"GCP", gcpP.Firestore, "pk"},
	}

	for _, p := range providers {
		t.Run(p.name, func(t *testing.T) {
			err := p.d.CreateTable(ctx, driver.TableConfig{
				Name:         "stream-table",
				PartitionKey: p.pk,
			})
			if err != nil {
				t.Fatalf("CreateTable: %v", err)
			}

			// Enable streams
			err = p.d.UpdateStreamConfig(ctx, "stream-table", driver.StreamConfig{
				Enabled:  true,
				ViewType: "NEW_AND_OLD_IMAGES",
			})
			if err != nil {
				t.Fatalf("UpdateStreamConfig: %v", err)
			}

			// Put item -> INSERT
			err = p.d.PutItem(ctx, "stream-table", map[string]any{
				p.pk:   "stream-1",
				"data": "initial",
			})
			if err != nil {
				t.Fatalf("PutItem: %v", err)
			}

			// Modify item -> MODIFY
			err = p.d.PutItem(ctx, "stream-table", map[string]any{
				p.pk:   "stream-1",
				"data": "modified",
			})
			if err != nil {
				t.Fatalf("PutItem modify: %v", err)
			}

			// Delete item -> REMOVE
			err = p.d.DeleteItem(ctx, "stream-table", map[string]any{p.pk: "stream-1"})
			if err != nil {
				t.Fatalf("DeleteItem: %v", err)
			}

			// Get stream records
			iter, err := p.d.GetStreamRecords(ctx, "stream-table", 10, "")
			if err != nil {
				t.Fatalf("GetStreamRecords: %v", err)
			}
			if len(iter.Records) < 3 {
				t.Errorf("expected at least 3 stream records (INSERT/MODIFY/REMOVE), got %d", len(iter.Records))
			}

			// Verify event types
			eventTypes := make(map[string]bool)
			for _, r := range iter.Records {
				eventTypes[r.EventType] = true
			}
			for _, expected := range []string{"INSERT", "MODIFY", "REMOVE"} {
				if !eventTypes[expected] {
					t.Errorf("expected event type %s in stream records", expected)
				}
			}

			// Verify sequence numbers are ordered
			for i := 1; i < len(iter.Records); i++ {
				if iter.Records[i].SequenceNumber <= iter.Records[i-1].SequenceNumber {
					t.Errorf("expected increasing sequence numbers, got %s <= %s",
						iter.Records[i].SequenceNumber, iter.Records[i-1].SequenceNumber)
				}
			}
		})
	}
}

// A canceled transaction names its failed operations through the library.
func TestDynamoDBCancellationReasonDetail(t *testing.T) {
	ctx := context.Background()
	p := cloudemu.NewAWS()

	if err := p.DynamoDB.CreateTable(ctx, driver.TableConfig{Name: "t", PartitionKey: "pk"}); err != nil {
		t.Fatalf("CreateTable: %v", err)
	}

	if err := p.DynamoDB.PutItem(ctx, "t", map[string]any{"pk": "exists"}); err != nil {
		t.Fatalf("PutItem: %v", err)
	}

	err := p.DynamoDB.TransactWrite(ctx, []driver.TransactOp{
		{Kind: driver.TransactPut, Table: "t", Item: map[string]any{"pk": "new"}},
		{Kind: driver.TransactPut, Table: "t", Item: map[string]any{"pk": "exists"},
			Condition: driver.Condition{Expression: "attribute_not_exists(pk)"}},
	}, "")

	if got := cerrors.ReasonOf(err); got != driver.ReasonTransactionCanceled {
		t.Fatalf("reason = %q, want %q (%v)", got, driver.ReasonTransactionCanceled, err)
	}

	canceled, ok := cerrors.DetailOf[driver.CancellationReasons](err)
	if !ok || !slices.Equal(canceled.FailedConditions, []int{1}) {
		t.Fatalf("detail = %+v, want FailedConditions [1]", canceled)
	}
}

func TestTransactWriteItems(t *testing.T) {
	ctx := context.Background()
	awsP := cloudemu.NewAWS()
	azureP := cloudemu.NewAzure()
	gcpP := cloudemu.NewGCP()

	providers := []struct {
		name string
		d    driver.Database
		pk   string
	}{
		{"AWS", awsP.DynamoDB, "pk"},
		{"Azure", azureP.CosmosDB, "pk"},
		{"GCP", gcpP.Firestore, "pk"},
	}

	for _, p := range providers {
		t.Run(p.name, func(t *testing.T) {
			err := p.d.CreateTable(ctx, driver.TableConfig{
				Name:         "txn-table",
				PartitionKey: p.pk,
			})
			if err != nil {
				t.Fatalf("CreateTable: %v", err)
			}

			// Seed an item to delete
			err = p.d.PutItem(ctx, "txn-table", map[string]any{
				p.pk:   "to-delete",
				"data": "will be removed",
			})
			if err != nil {
				t.Fatalf("PutItem seed: %v", err)
			}

			// Transact: put 2 items and delete 1
			err = p.d.TransactWriteItems(ctx, "txn-table",
				[]map[string]any{
					{p.pk: "txn-1", "data": "first"},
					{p.pk: "txn-2", "data": "second"},
				},
				[]map[string]any{
					{p.pk: "to-delete"},
				},
			)
			if err != nil {
				t.Fatalf("TransactWriteItems: %v", err)
			}

			// Verify puts
			item1, err := p.d.GetItem(ctx, "txn-table", map[string]any{p.pk: "txn-1"})
			if err != nil {
				t.Fatalf("GetItem txn-1: %v", err)
			}
			if item1["data"] != "first" {
				t.Errorf("expected data=first, got %v", item1["data"])
			}

			item2, err := p.d.GetItem(ctx, "txn-table", map[string]any{p.pk: "txn-2"})
			if err != nil {
				t.Fatalf("GetItem txn-2: %v", err)
			}
			if item2["data"] != "second" {
				t.Errorf("expected data=second, got %v", item2["data"])
			}

			// Verify delete
			_, err = p.d.GetItem(ctx, "txn-table", map[string]any{p.pk: "to-delete"})
			if err == nil {
				t.Errorf("expected error for deleted item, got nil")
			}
		})
	}
}

func TestUpdateItemAWS(t *testing.T) {
	ctx := context.Background()
	p := cloudemu.NewAWS()

	if err := p.DynamoDB.CreateTable(ctx, driver.TableConfig{
		Name: "users", PartitionKey: "pk", SortKey: "sk",
	}); err != nil {
		t.Fatal(err)
	}

	// Put initial item
	if err := p.DynamoDB.PutItem(ctx, "users", map[string]any{
		"pk": "user1", "sk": "profile", "name": "Alice", "age": 30, "city": "NYC",
	}); err != nil {
		t.Fatal(err)
	}

	// SET: update name and add new field
	updated, err := p.DynamoDB.UpdateItem(ctx, driver.UpdateItemInput{
		Table: "users",
		Key:   map[string]any{"pk": "user1", "sk": "profile"},
		Actions: []driver.UpdateAction{
			{Action: "SET", Field: "name", Value: "Alice Smith"},
			{Action: "SET", Field: "email", Value: "alice@example.com"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	if updated["name"] != "Alice Smith" {
		t.Errorf("expected 'Alice Smith', got %v", updated["name"])
	}

	if updated["email"] != "alice@example.com" {
		t.Errorf("expected 'alice@example.com', got %v", updated["email"])
	}

	if updated["age"] != 30 {
		t.Errorf("expected age 30 preserved, got %v", updated["age"])
	}

	// REMOVE: remove city field
	updated, err = p.DynamoDB.UpdateItem(ctx, driver.UpdateItemInput{
		Table: "users",
		Key:   map[string]any{"pk": "user1", "sk": "profile"},
		Actions: []driver.UpdateAction{
			{Action: "REMOVE", Field: "city"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	if _, hasCityField := updated["city"]; hasCityField {
		t.Error("expected city field to be removed")
	}

	if updated["name"] != "Alice Smith" {
		t.Errorf("expected name preserved as 'Alice Smith', got %v", updated["name"])
	}

	// Verify via GetItem
	got, err := p.DynamoDB.GetItem(ctx, "users", map[string]any{"pk": "user1", "sk": "profile"})
	if err != nil {
		t.Fatal(err)
	}

	if got["name"] != "Alice Smith" {
		t.Errorf("GetItem: expected 'Alice Smith', got %v", got["name"])
	}

	if got["email"] != "alice@example.com" {
		t.Errorf("GetItem: expected 'alice@example.com', got %v", got["email"])
	}

	if _, hasCityField := got["city"]; hasCityField {
		t.Error("GetItem: expected city field to be removed")
	}
}

func TestUpdateItemAzure(t *testing.T) {
	ctx := context.Background()
	p := cloudemu.NewAzure()

	if err := p.CosmosDB.CreateTable(ctx, driver.TableConfig{
		Name: "users", PartitionKey: "pk", SortKey: "sk",
	}); err != nil {
		t.Fatal(err)
	}

	if err := p.CosmosDB.PutItem(ctx, "users", map[string]any{
		"pk": "user1", "sk": "profile", "name": "Alice", "age": 30, "city": "NYC",
	}); err != nil {
		t.Fatal(err)
	}

	// SET fields
	updated, err := p.CosmosDB.UpdateItem(ctx, driver.UpdateItemInput{
		Table: "users",
		Key:   map[string]any{"pk": "user1", "sk": "profile"},
		Actions: []driver.UpdateAction{
			{Action: "SET", Field: "name", Value: "Alice Smith"},
			{Action: "SET", Field: "email", Value: "alice@example.com"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	if updated["name"] != "Alice Smith" {
		t.Errorf("expected 'Alice Smith', got %v", updated["name"])
	}

	if updated["email"] != "alice@example.com" {
		t.Errorf("expected 'alice@example.com', got %v", updated["email"])
	}

	if updated["age"] != 30 {
		t.Errorf("expected age 30 preserved, got %v", updated["age"])
	}

	// REMOVE field
	updated, err = p.CosmosDB.UpdateItem(ctx, driver.UpdateItemInput{
		Table: "users",
		Key:   map[string]any{"pk": "user1", "sk": "profile"},
		Actions: []driver.UpdateAction{
			{Action: "REMOVE", Field: "city"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	if _, hasCityField := updated["city"]; hasCityField {
		t.Error("expected city field to be removed")
	}

	// Verify via GetItem
	got, err := p.CosmosDB.GetItem(ctx, "users", map[string]any{"pk": "user1", "sk": "profile"})
	if err != nil {
		t.Fatal(err)
	}

	if got["name"] != "Alice Smith" {
		t.Errorf("GetItem: expected 'Alice Smith', got %v", got["name"])
	}
}

func TestUpdateItemGCP(t *testing.T) {
	ctx := context.Background()
	p := cloudemu.NewGCP()

	if err := p.Firestore.CreateTable(ctx, driver.TableConfig{
		Name: "users", PartitionKey: "pk", SortKey: "sk",
	}); err != nil {
		t.Fatal(err)
	}

	if err := p.Firestore.PutItem(ctx, "users", map[string]any{
		"pk": "user1", "sk": "profile", "name": "Alice", "age": 30, "city": "NYC",
	}); err != nil {
		t.Fatal(err)
	}

	// SET fields
	updated, err := p.Firestore.UpdateItem(ctx, driver.UpdateItemInput{
		Table: "users",
		Key:   map[string]any{"pk": "user1", "sk": "profile"},
		Actions: []driver.UpdateAction{
			{Action: "SET", Field: "name", Value: "Alice Smith"},
			{Action: "SET", Field: "email", Value: "alice@example.com"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	if updated["name"] != "Alice Smith" {
		t.Errorf("expected 'Alice Smith', got %v", updated["name"])
	}

	if updated["email"] != "alice@example.com" {
		t.Errorf("expected 'alice@example.com', got %v", updated["email"])
	}

	if updated["age"] != 30 {
		t.Errorf("expected age 30 preserved, got %v", updated["age"])
	}

	// REMOVE field
	updated, err = p.Firestore.UpdateItem(ctx, driver.UpdateItemInput{
		Table: "users",
		Key:   map[string]any{"pk": "user1", "sk": "profile"},
		Actions: []driver.UpdateAction{
			{Action: "REMOVE", Field: "city"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	if _, hasCityField := updated["city"]; hasCityField {
		t.Error("expected city field to be removed")
	}

	// Verify via GetItem
	got, err := p.Firestore.GetItem(ctx, "users", map[string]any{"pk": "user1", "sk": "profile"})
	if err != nil {
		t.Fatal(err)
	}

	if got["name"] != "Alice Smith" {
		t.Errorf("GetItem: expected 'Alice Smith', got %v", got["name"])
	}
}

func TestUpdateItemMissingKey(t *testing.T) {
	ctx := context.Background()

	// DynamoDB UpdateItem upserts: an update against a missing key creates the
	// item. Cosmos DB and Firestore instead require the document to exist, so
	// they return NotFound: the semantics diverge by provider.
	t.Run("AWS", func(t *testing.T) {
		p := cloudemu.NewAWS()

		if err := p.DynamoDB.CreateTable(ctx, driver.TableConfig{
			Name: "t1", PartitionKey: "pk",
		}); err != nil {
			t.Fatal(err)
		}

		if _, err := p.DynamoDB.UpdateItem(ctx, driver.UpdateItemInput{
			Table:   "t1",
			Key:     map[string]any{"pk": "missing"},
			Actions: []driver.UpdateAction{{Action: "SET", Field: "x", Value: 1}},
		}); err != nil {
			t.Fatalf("UpdateItem should upsert, got %v", err)
		}

		item, err := p.DynamoDB.GetItem(ctx, "t1", map[string]any{"pk": "missing"})
		if err != nil {
			t.Fatalf("GetItem after upsert: %v", err)
		}
		if item == nil {
			t.Fatal("UpdateItem should have created the item")
		}
	})

	t.Run("Azure", func(t *testing.T) {
		p := cloudemu.NewAzure()

		if err := p.CosmosDB.CreateTable(ctx, driver.TableConfig{
			Name: "t1", PartitionKey: "pk",
		}); err != nil {
			t.Fatal(err)
		}

		_, err := p.CosmosDB.UpdateItem(ctx, driver.UpdateItemInput{
			Table:   "t1",
			Key:     map[string]any{"pk": "missing"},
			Actions: []driver.UpdateAction{{Action: "SET", Field: "x", Value: 1}},
		})
		if !cerrors.IsNotFound(err) {
			t.Errorf("expected NotFound, got %v", err)
		}
	})

	t.Run("GCP", func(t *testing.T) {
		p := cloudemu.NewGCP()

		if err := p.Firestore.CreateTable(ctx, driver.TableConfig{
			Name: "t1", PartitionKey: "pk",
		}); err != nil {
			t.Fatal(err)
		}

		_, err := p.Firestore.UpdateItem(ctx, driver.UpdateItemInput{
			Table:   "t1",
			Key:     map[string]any{"pk": "missing"},
			Actions: []driver.UpdateAction{{Action: "SET", Field: "x", Value: 1}},
		})
		if !cerrors.IsNotFound(err) {
			t.Errorf("expected NotFound, got %v", err)
		}
	})
}

func TestUpdateItemTableNotFound(t *testing.T) {
	ctx := context.Background()

	t.Run("AWS", func(t *testing.T) {
		p := cloudemu.NewAWS()

		_, err := p.DynamoDB.UpdateItem(ctx, driver.UpdateItemInput{
			Table:   "nonexistent",
			Key:     map[string]any{"pk": "x"},
			Actions: []driver.UpdateAction{{Action: "SET", Field: "x", Value: 1}},
		})
		if !cerrors.IsNotFound(err) {
			t.Errorf("expected NotFound, got %v", err)
		}
	})

	t.Run("Azure", func(t *testing.T) {
		p := cloudemu.NewAzure()

		_, err := p.CosmosDB.UpdateItem(ctx, driver.UpdateItemInput{
			Table:   "nonexistent",
			Key:     map[string]any{"pk": "x"},
			Actions: []driver.UpdateAction{{Action: "SET", Field: "x", Value: 1}},
		})
		if !cerrors.IsNotFound(err) {
			t.Errorf("expected NotFound, got %v", err)
		}
	})

	t.Run("GCP", func(t *testing.T) {
		p := cloudemu.NewGCP()

		_, err := p.Firestore.UpdateItem(ctx, driver.UpdateItemInput{
			Table:   "nonexistent",
			Key:     map[string]any{"pk": "x"},
			Actions: []driver.UpdateAction{{Action: "SET", Field: "x", Value: 1}},
		})
		if !cerrors.IsNotFound(err) {
			t.Errorf("expected NotFound, got %v", err)
		}
	})
}

func TestUpdateItemInvalidAction(t *testing.T) {
	ctx := context.Background()
	p := cloudemu.NewAWS()

	if err := p.DynamoDB.CreateTable(ctx, driver.TableConfig{
		Name: "t1", PartitionKey: "pk",
	}); err != nil {
		t.Fatal(err)
	}

	if err := p.DynamoDB.PutItem(ctx, "t1", map[string]any{"pk": "k1", "v": 1}); err != nil {
		t.Fatal(err)
	}

	_, err := p.DynamoDB.UpdateItem(ctx, driver.UpdateItemInput{
		Table:   "t1",
		Key:     map[string]any{"pk": "k1"},
		Actions: []driver.UpdateAction{{Action: "INVALID", Field: "v", Value: 2}},
	})
	if err == nil {
		t.Error("expected error for invalid action, got nil")
	}
}

func TestUpdateItemWithStreams(t *testing.T) {
	ctx := context.Background()
	p := cloudemu.NewAWS()

	if err := p.DynamoDB.CreateTable(ctx, driver.TableConfig{
		Name: "t1", PartitionKey: "pk",
	}); err != nil {
		t.Fatal(err)
	}

	if err := p.DynamoDB.UpdateStreamConfig(ctx, "t1", driver.StreamConfig{
		Enabled: true, ViewType: "NEW_AND_OLD_IMAGES",
	}); err != nil {
		t.Fatal(err)
	}

	if err := p.DynamoDB.PutItem(ctx, "t1", map[string]any{"pk": "k1", "val": "old"}); err != nil {
		t.Fatal(err)
	}

	_, err := p.DynamoDB.UpdateItem(ctx, driver.UpdateItemInput{
		Table:   "t1",
		Key:     map[string]any{"pk": "k1"},
		Actions: []driver.UpdateAction{{Action: "SET", Field: "val", Value: "new"}},
	})
	if err != nil {
		t.Fatal(err)
	}

	iter, err := p.DynamoDB.GetStreamRecords(ctx, "t1", 10, "")
	if err != nil {
		t.Fatal(err)
	}

	// Should have INSERT (from PutItem) + MODIFY (from UpdateItem)
	if len(iter.Records) != 2 {
		t.Fatalf("expected 2 stream records, got %d", len(iter.Records))
	}

	modifyRec := iter.Records[1]
	if modifyRec.EventType != "MODIFY" {
		t.Errorf("expected MODIFY event, got %s", modifyRec.EventType)
	}

	if modifyRec.OldImage["val"] != "old" {
		t.Errorf("expected old image val='old', got %v", modifyRec.OldImage["val"])
	}

	if modifyRec.NewImage["val"] != "new" {
		t.Errorf("expected new image val='new', got %v", modifyRec.NewImage["val"])
	}
}

// ─── Global Secondary Indexes ───────────────────────────────────────────

func TestGSIOperationsAWS(t *testing.T) {
	ctx := context.Background()
	p := cloudemu.NewAWS()
	testGSIOperations(t, ctx, p.DynamoDB)
}

func TestGSIOperationsAzure(t *testing.T) {
	ctx := context.Background()
	p := cloudemu.NewAzure()
	testGSIOperations(t, ctx, p.CosmosDB)
}

func TestGSIOperationsGCP(t *testing.T) {
	ctx := context.Background()
	p := cloudemu.NewGCP()
	testGSIOperations(t, ctx, p.Firestore)
}

func testGSIOperations(t *testing.T, ctx context.Context, d driver.Database) {
	t.Helper()

	// Create table with no GSIs.
	err := d.CreateTable(ctx, driver.TableConfig{
		Name:         "users",
		PartitionKey: "id",
		SortKey:      "created",
	})
	if err != nil {
		t.Fatalf("CreateTable: %v", err)
	}

	// Initially no indexes.
	indexes, err := d.ListIndexes(ctx, "users")
	if err != nil {
		t.Fatalf("ListIndexes: %v", err)
	}

	if len(indexes) != 0 {
		t.Errorf("expected 0 indexes, got %d", len(indexes))
	}

	// Create a GSI.
	info, err := d.CreateIndex(ctx, "users", driver.GSIConfig{
		Name: "email-index", PartitionKey: "email", SortKey: "created",
	})
	if err != nil {
		t.Fatalf("CreateIndex: %v", err)
	}

	if info.Name != "email-index" {
		t.Errorf("expected index name email-index, got %s", info.Name)
	}

	if info.Status != "ACTIVE" {
		t.Errorf("expected status ACTIVE, got %s", info.Status)
	}

	// Describe the index.
	desc, err := d.DescribeIndex(ctx, "users", "email-index")
	if err != nil {
		t.Fatalf("DescribeIndex: %v", err)
	}

	if desc.PartitionKey != "email" {
		t.Errorf("expected partition key email, got %s", desc.PartitionKey)
	}

	// List should show 1 index.
	indexes, err = d.ListIndexes(ctx, "users")
	if err != nil {
		t.Fatalf("ListIndexes: %v", err)
	}

	if len(indexes) != 1 {
		t.Errorf("expected 1 index, got %d", len(indexes))
	}

	// Put some items and query via GSI.
	_ = d.PutItem(ctx, "users", map[string]any{"id": "1", "email": "alice@test.com", "created": "2025-01-01"})
	_ = d.PutItem(ctx, "users", map[string]any{"id": "2", "email": "alice@test.com", "created": "2025-06-01"})
	_ = d.PutItem(ctx, "users", map[string]any{"id": "3", "email": "bob@test.com", "created": "2025-03-01"})

	result, err := d.Query(ctx, driver.QueryInput{
		Table:     "users",
		IndexName: "email-index",
		KeyCondition: driver.KeyCondition{
			PartitionKey: "email",
			PartitionVal: "alice@test.com",
		},
	})
	if err != nil {
		t.Fatalf("Query via GSI: %v", err)
	}

	if result.Count != 2 {
		t.Errorf("expected 2 items for alice@test.com via GSI, got %d", result.Count)
	}

	// Duplicate index name should fail.
	_, err = d.CreateIndex(ctx, "users", driver.GSIConfig{
		Name: "email-index", PartitionKey: "name",
	})
	if err == nil {
		t.Error("expected error for duplicate index, got nil")
	}

	// Delete the index.
	err = d.DeleteIndex(ctx, "users", "email-index")
	if err != nil {
		t.Fatalf("DeleteIndex: %v", err)
	}

	// Describe should fail after delete.
	_, err = d.DescribeIndex(ctx, "users", "email-index")
	if !cerrors.IsNotFound(err) {
		t.Errorf("expected NotFound after delete, got %v", err)
	}

	// Query via deleted index should fail.
	_, err = d.Query(ctx, driver.QueryInput{
		Table:     "users",
		IndexName: "email-index",
		KeyCondition: driver.KeyCondition{
			PartitionKey: "email",
			PartitionVal: "alice@test.com",
		},
	})
	if !cerrors.IsNotFound(err) {
		t.Errorf("expected NotFound for deleted index query, got %v", err)
	}

	// Error: table not found.
	_, err = d.CreateIndex(ctx, "no-table", driver.GSIConfig{Name: "idx"})
	if !cerrors.IsNotFound(err) {
		t.Errorf("expected NotFound for missing table, got %v", err)
	}
}

// TestFirestoreReadStartsTransaction opens a transaction with a read through
// the library and gets the same conflict check as the server.
func TestFirestoreReadStartsTransaction(t *testing.T) {
	ctx := context.Background()
	p := cloudemu.NewGCP()
	db := driver.FirestoreDefaultDatabase
	doc := driver.FirestoreDocument{Collection: "cities", ID: "SF"}

	commit := func(tx string) error {
		_, err := p.Firestore.Commit(ctx, driver.FirestoreCommit{
			Project: "p", Database: db, Transaction: tx,
			Writes: []driver.FirestoreWrite{{FirestoreDocument: doc, Fields: map[string]any{"n": int64(1)}}},
		})

		return err
	}

	if err := commit(""); err != nil {
		t.Fatal(err)
	}

	read, err := p.Firestore.ReadDocuments(ctx, driver.FirestoreRead{
		Project: "p", Database: db, Documents: []driver.FirestoreDocument{doc},
		NewTransaction: &driver.FirestoreTransactionOptions{},
	})
	if err != nil || read.Transaction == "" {
		t.Fatalf("ReadDocuments opened no transaction: %+v, %v", read, err)
	}

	query, err := p.Firestore.RunQuery(ctx, driver.FirestoreQuery{
		Project: "p", Database: db, From: []driver.FirestoreCollectionSelector{{CollectionID: "cities"}},
		NewTransaction: &driver.FirestoreTransactionOptions{},
	})
	if err != nil || query.Transaction == "" {
		t.Fatalf("RunQuery opened no transaction: %+v, %v", query, err)
	}

	if err := commit(read.Transaction); err != nil {
		t.Fatalf("commit of the first transaction: %v", err)
	}

	if err := commit(query.Transaction); cerrors.GetCode(err) != cerrors.Aborted {
		t.Errorf("commit after a conflicting write = %v, want Aborted", err)
	}
}
