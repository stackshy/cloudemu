package aws_test

import (
	"context"
	"strconv"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/route53"
	"github.com/aws/aws-sdk-go-v2/service/route53/types"
)

func TestRoute53Refusals(t *testing.T) {
	refs := 0
	// zone makes a new hosted zone, private when it has a VPC.
	zone := func(ctx context.Context, c *route53.Client, vpc *types.VPC) (*string, error) {
		refs++

		out, err := c.CreateHostedZone(ctx, &route53.CreateHostedZoneInput{
			Name: aws.String("example.com"), CallerReference: aws.String(strconv.Itoa(refs)), VPC: vpc,
		})
		if err != nil {
			return nil, err
		}

		return out.HostedZone.Id, nil
	}
	change := func(name string, action types.ChangeAction, rr types.ResourceRecordSet) refusal {
		return refusal{"change " + name, func(ctx context.Context, cfg aws.Config) error {
			c := route53.NewFromConfig(cfg)

			id, err := zone(ctx, c, nil)
			if err != nil {
				return nil
			}

			_, err = c.ChangeResourceRecordSets(ctx, &route53.ChangeResourceRecordSetsInput{
				HostedZoneId: id, ChangeBatch: &types.ChangeBatch{Changes: []types.Change{{Action: action, ResourceRecordSet: &rr}}},
			})

			return err
		}}
	}
	values := func(vs ...string) (out []types.ResourceRecord) {
		for _, v := range vs {
			out = append(out, types.ResourceRecord{Value: aws.String(v)})
		}

		return out
	}
	vpc := func(id string) *types.VPC {
		return &types.VPC{VPCId: aws.String(id), VPCRegion: types.VPCRegionUsEast1}
	}
	disassociate := func(name, id string) refusal {
		return refusal{name, func(ctx context.Context, cfg aws.Config) error {
			c := route53.NewFromConfig(cfg)

			zoneID, err := zone(ctx, c, vpc("vpc-1"))
			if err != nil {
				return nil
			}

			_, err = c.DisassociateVPCFromHostedZone(ctx, &route53.DisassociateVPCFromHostedZoneInput{HostedZoneId: zoneID, VPC: vpc(id)})

			return err
		}}
	}
	alias := &types.AliasTarget{DNSName: aws.String("b.example.com."), HostedZoneId: aws.String("Z1")}
	sub, ttl := aws.String("a.example.com"), aws.Int64(60)

	checkRefusals(t, "route53", []refusal{
		change("no type", types.ChangeActionCreate, types.ResourceRecordSet{Name: sub}),
		change("type", types.ChangeActionCreate, types.ResourceRecordSet{Name: sub, Type: "X"}),
		change("no ttl", types.ChangeActionCreate, types.ResourceRecordSet{Name: sub, Type: "A", ResourceRecords: values("192.0.2.1")}),
		change("no values", types.ChangeActionCreate, types.ResourceRecordSet{Name: sub, Type: "A", TTL: ttl}),
		change("alias with zero ttl", types.ChangeActionCreate, types.ResourceRecordSet{Name: sub, Type: "A", TTL: aws.Int64(0), AliasTarget: alias}),
		change("apex cname", types.ChangeActionCreate, types.ResourceRecordSet{
			Name: aws.String("example.com"), Type: "CNAME", TTL: ttl, ResourceRecords: values("b.example.net"),
		}),
		change("two cname values", types.ChangeActionCreate, types.ResourceRecordSet{
			Name: sub, Type: "CNAME", TTL: ttl, ResourceRecords: values("b.example.net", "c.example.net"),
		}),
		change("weight", types.ChangeActionCreate, types.ResourceRecordSet{
			Name: sub, Type: "A", TTL: ttl, Weight: aws.Int64(1), ResourceRecords: values("192.0.2.1"),
		}),
		change("ipv4", types.ChangeActionCreate, types.ResourceRecordSet{Name: sub, Type: "A", TTL: ttl, ResourceRecords: values("x")}),
		change("ipv6", types.ChangeActionDelete, types.ResourceRecordSet{Name: sub, Type: "AAAA", TTL: ttl, ResourceRecords: values("x")}),
		change("action", "MOVE", types.ResourceRecordSet{Name: sub, Type: "A", TTL: ttl, ResourceRecords: values("192.0.2.1")}),
		change("delete missing", types.ChangeActionDelete, types.ResourceRecordSet{Name: sub, Type: "A", TTL: ttl, ResourceRecords: values("192.0.2.1")}),
		{"change in no zone", func(ctx context.Context, cfg aws.Config) error {
			_, err := route53.NewFromConfig(cfg).ChangeResourceRecordSets(ctx, &route53.ChangeResourceRecordSetsInput{
				HostedZoneId: aws.String("ZNONE"), ChangeBatch: &types.ChangeBatch{},
			})

			return err
		}},
		{"associate public zone", func(ctx context.Context, cfg aws.Config) error {
			c := route53.NewFromConfig(cfg)

			id, err := zone(ctx, c, nil)
			if err != nil {
				return nil
			}

			_, err = c.AssociateVPCWithHostedZone(ctx, &route53.AssociateVPCWithHostedZoneInput{HostedZoneId: id, VPC: vpc("vpc-1")})

			return err
		}},
		{"associate no zone", func(ctx context.Context, cfg aws.Config) error {
			_, err := route53.NewFromConfig(cfg).AssociateVPCWithHostedZone(ctx, &route53.AssociateVPCWithHostedZoneInput{
				HostedZoneId: aws.String("ZNONE"), VPC: vpc("vpc-1"),
			})

			return err
		}},
		{"disassociate no zone", func(ctx context.Context, cfg aws.Config) error {
			_, err := route53.NewFromConfig(cfg).DisassociateVPCFromHostedZone(ctx, &route53.DisassociateVPCFromHostedZoneInput{
				HostedZoneId: aws.String("ZNONE"), VPC: vpc("vpc-1"),
			})

			return err
		}},
		{"zones of no region", func(ctx context.Context, cfg aws.Config) error {
			_, err := route53.NewFromConfig(cfg).ListHostedZonesByVPC(ctx, &route53.ListHostedZonesByVPCInput{VPCId: aws.String("vpc-1")})

			return err
		}},
		disassociate("disassociate other", "vpc-2"), disassociate("disassociate last", "vpc-1"),
	})
}
