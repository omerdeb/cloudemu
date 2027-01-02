package cache_test

import (
	"errors"
	"net/http"
	"reflect"
	"testing"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/redis/armredis/v3"
)

func TestSDKAzureCacheRejectsTierDowngrades(t *testing.T) {
	for _, tc := range []struct {
		from, to armredis.SKUName
		family   armredis.SKUFamily
		shards   *int32
	}{
		{armredis.SKUNamePremium, armredis.SKUNameStandard, armredis.SKUFamilyP, to.Ptr[int32](2)},
		{armredis.SKUNameStandard, armredis.SKUNameBasic, armredis.SKUFamilyC, nil},
	} {
		t.Run(string(tc.from)+" to "+string(tc.to), func(t *testing.T) {
			ctx := t.Context()
			client := newRedisClient(t)
			const name = "tier-cache"
			originalSKU := &armredis.SKU{Name: to.Ptr(tc.from), Family: to.Ptr(tc.family), Capacity: to.Ptr[int32](1)}
			create, err := client.BeginCreate(ctx, testRG, name, armredis.CreateParameters{
				Location: to.Ptr("eastus"),
				Tags:     map[string]*string{"original": to.Ptr("yes")},
				Properties: &armredis.CreateProperties{
					SKU:        originalSKU,
					ShardCount: tc.shards,
				},
			}, nil)
			if err != nil {
				t.Fatal(err)
			}

			if _, err := create.PollUntilDone(ctx, nil); err != nil {
				t.Fatal(err)
			}

			assertRejected := func(method string, err error) {
				t.Helper()

				var response *azcore.ResponseError
				if !errors.As(err, &response) || response.StatusCode != http.StatusBadRequest {
					t.Fatalf("%s downgrade returned %v, want HTTP 400", method, err)
				}

				got, err := client.Get(ctx, testRG, name, nil)
				if err != nil {
					t.Fatal(err)
				}

				if got.Properties == nil || !reflect.DeepEqual(got.Properties.SKU, originalSKU) ||
					!reflect.DeepEqual(got.Properties.ShardCount, tc.shards) {
					t.Fatalf("%s changed the SKU or shard count: %+v", method, got.Properties)
				}

				if len(got.Tags) != 1 || got.Tags["original"] == nil || *got.Tags["original"] != "yes" {
					t.Fatalf("%s changed the stored tags: %v", method, got.Tags)
				}
			}

			lowerSKU := &armredis.SKU{Name: to.Ptr(tc.to), Family: to.Ptr(armredis.SKUFamilyC), Capacity: to.Ptr[int32](1)}
			replacementTags := map[string]*string{"changed": to.Ptr("yes")}
			_, err = client.BeginCreate(ctx, testRG, name, armredis.CreateParameters{
				Location:   to.Ptr("eastus"),
				Properties: &armredis.CreateProperties{SKU: lowerSKU},
				Tags:       replacementTags,
			}, nil)
			assertRejected(http.MethodPut, err)

			_, err = client.BeginUpdate(ctx, testRG, name, armredis.UpdateParameters{
				Properties: &armredis.UpdateProperties{SKU: lowerSKU},
				Tags:       replacementTags,
			}, nil)
			assertRejected(http.MethodPatch, err)
		})
	}
}
