//go:build unix

package main

import (
	"context"
	"errors"
	"fmt"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/acm"
	acmtypes "github.com/aws/aws-sdk-go-v2/service/acm/types"
	"github.com/aws/aws-sdk-go-v2/service/cloudfront"
	cftypes "github.com/aws/aws-sdk-go-v2/service/cloudfront/types"
	elb "github.com/aws/aws-sdk-go-v2/service/elasticloadbalancingv2"
	elbtypes "github.com/aws/aws-sdk-go-v2/service/elasticloadbalancingv2/types"
	"github.com/aws/aws-sdk-go-v2/service/globalaccelerator"
	gatypes "github.com/aws/aws-sdk-go-v2/service/globalaccelerator/types"
	"github.com/aws/aws-sdk-go-v2/service/location"
	loctypes "github.com/aws/aws-sdk-go-v2/service/location/types"
	"github.com/aws/aws-sdk-go-v2/service/networkfirewall"
	nftypes "github.com/aws/aws-sdk-go-v2/service/networkfirewall/types"
	"github.com/aws/aws-sdk-go-v2/service/route53"
	r53types "github.com/aws/aws-sdk-go-v2/service/route53/types"
	"github.com/aws/aws-sdk-go-v2/service/route53resolver"
	r53rtypes "github.com/aws/aws-sdk-go-v2/service/route53resolver/types"
	"github.com/aws/aws-sdk-go-v2/service/vpclattice"
	latticetypes "github.com/aws/aws-sdk-go-v2/service/vpclattice/types"
	"github.com/aws/aws-sdk-go-v2/service/wafv2"
	waftypes "github.com/aws/aws-sdk-go-v2/service/wafv2/types"

	"github.com/stackshy/cloudemu/v2/internal/servetest"
)

// awsEdgeRows are the state round-trip rows of the AWS edge, DNS and network
// services.
func awsEdgeRows() []servetest.Case {
	return []servetest.Case{
		{Name: "aws/cloudfront/distribution", Create: cfDistCreate, Read: cfDistRead, Want: cfDistWant()},
		{Name: "aws/globalaccelerator/accelerator", Create: gaCreate, Read: gaRead, Want: gaWant()},
		{Name: "aws/route53/zone", Create: r53ZoneCreate, Read: r53ZoneRead, Want: r53ZoneWant()},
		{Name: "aws/route53resolver/rule", Create: r53RuleCreate, Read: r53RuleRead, Want: r53RuleWant()},
		{Name: "aws/acm/certificate", Create: acmCertCreate, Read: acmCertRead, Want: acmCertWant()},
		{Name: "aws/elb/load-balancer", Create: elbCreate, Read: elbRead, Want: elbWant()},
		{Name: "aws/networkfirewall/firewall", Create: nfwCreate, Read: nfwRead, Want: nfwWant()},
		{Name: "aws/vpclattice/service", Create: latticeCreate, Read: latticeRead, Want: latticeWant()},
		{Name: "aws/wafv2/web-acl", Create: wafCreate, Read: wafRead, Check: wafCheckLockToken, Want: wafWant()},
		{Name: "aws/location/place-index", Create: locCreate, Read: locRead, Want: locWant()},
	}
}

func cfDistCreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	c := cloudfront.NewFromConfig(awsRowConfig(e))

	out, err := c.CreateDistributionWithTags(ctx, &cloudfront.CreateDistributionWithTagsInput{
		DistributionConfigWithTags: &cftypes.DistributionConfigWithTags{
			DistributionConfig: &cftypes.DistributionConfig{
				CallerReference: aws.String("rt-cf"), Comment: aws.String("round trip"), Enabled: aws.Bool(true),
				PriceClass: cftypes.PriceClassPriceClass100, HttpVersion: cftypes.HttpVersionHttp2and3,
				DefaultRootObject: aws.String("index.html"),
				Origins: &cftypes.Origins{Quantity: aws.Int32(1), Items: []cftypes.Origin{{
					Id: aws.String("app"), DomainName: aws.String("app.example.com"), OriginPath: aws.String("/v1"),
					CustomHeaders: &cftypes.CustomHeaders{Quantity: aws.Int32(1), Items: []cftypes.OriginCustomHeader{
						{HeaderName: aws.String("X-Origin-Key"), HeaderValue: aws.String("rt-secret")},
					}},
					CustomOriginConfig: &cftypes.CustomOriginConfig{
						HTTPPort: aws.Int32(8080), HTTPSPort: aws.Int32(8443),
						OriginProtocolPolicy: cftypes.OriginProtocolPolicyHttpsOnly,
						OriginSslProtocols:   &cftypes.OriginSslProtocols{Quantity: aws.Int32(1), Items: []cftypes.SslProtocol{cftypes.SslProtocolTLSv12}},
					},
				}}},
				DefaultCacheBehavior: &cftypes.DefaultCacheBehavior{
					TargetOriginId: aws.String("app"), ViewerProtocolPolicy: cftypes.ViewerProtocolPolicyRedirectToHttps,
					MinTTL: aws.Int64(30), Compress: aws.Bool(true),
					ForwardedValues: &cftypes.ForwardedValues{
						QueryString: aws.Bool(true), Cookies: &cftypes.CookiePreference{Forward: cftypes.ItemSelectionAll},
					},
				},
				Restrictions: &cftypes.Restrictions{GeoRestriction: &cftypes.GeoRestriction{
					RestrictionType: cftypes.GeoRestrictionTypeWhitelist, Quantity: aws.Int32(1), Items: []string{"IN"},
				}},
			},
			Tags: &cftypes.Tags{Items: []cftypes.Tag{{Key: aws.String("env"), Value: aws.String("prod")}}},
		},
	})
	if err != nil {
		return nil, err
	}

	id := aws.ToString(out.Distribution.Id)

	inv, err := c.CreateInvalidation(ctx, &cloudfront.CreateInvalidationInput{
		DistributionId: aws.String(id),
		InvalidationBatch: &cftypes.InvalidationBatch{
			CallerReference: aws.String("rt-inv"), Paths: &cftypes.Paths{Quantity: aws.Int32(1), Items: []string{"/img/*"}},
		},
	})
	if err != nil {
		return nil, err
	}

	return servetest.Ref{
		"id": id, "arn": aws.ToString(out.Distribution.ARN), "invalidation": aws.ToString(inv.Invalidation.Id),
	}, nil
}

// cfDistWant is what cfDistCreate wrote, as cfDistRead reports it.
func cfDistWant() servetest.Observed {
	const (
		cfg    = "dist.Distribution.DistributionConfig."
		origin = cfg + "Origins.Items.0."
	)

	return servetest.Observed{
		cfg + "CallerReference":                                       `"rt-cf"`,
		cfg + "Comment":                                               `"round trip"`,
		cfg + "DefaultRootObject":                                     `"index.html"`,
		cfg + "PriceClass":                                            `"PriceClass_100"`,
		cfg + "HttpVersion":                                           `"http2and3"`,
		cfg + "Restrictions.GeoRestriction.Items.0":                   `"IN"`,
		cfg + "DefaultCacheBehavior.MinTTL":                           `30`,
		cfg + "DefaultCacheBehavior.ViewerProtocolPolicy":             `"redirect-to-https"`,
		origin + "OriginPath":                                         `"/v1"`,
		origin + "CustomHeaders.Items.0.HeaderValue":                  `"rt-secret"`,
		origin + "CustomOriginConfig.HTTPPort":                        `8080`,
		"tags.Tags.Items.0.Key":                                       `"env"`,
		"tags.Tags.Items.0.Value":                                     `"prod"`,
		"invalidation.Invalidation.InvalidationBatch.Paths.Items.0":   `"/img/*"`,
		"invalidation.Invalidation.InvalidationBatch.CallerReference": `"rt-inv"`,
	}
}

func cfDistRead(ctx context.Context, e *servetest.Env, r servetest.Ref) (servetest.Observed, error) {
	c := cloudfront.NewFromConfig(awsRowConfig(e))
	obs := servetest.Observed{}

	if err := seen(obs, "dist")(c.GetDistribution(ctx, &cloudfront.GetDistributionInput{Id: aws.String(r["id"])})); err != nil {
		return nil, notFound(err, "NoSuchDistribution")
	}

	return obs, errors.Join(
		seen(obs, "tags")(c.ListTagsForResource(ctx, &cloudfront.ListTagsForResourceInput{Resource: aws.String(r["arn"])})),
		seen(obs, "invalidation")(c.GetInvalidation(ctx, &cloudfront.GetInvalidationInput{
			DistributionId: aws.String(r["id"]), Id: aws.String(r["invalidation"]),
		})),
	)
}

func gaCreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	c := globalaccelerator.NewFromConfig(awsRowConfig(e))

	acc, err := c.CreateAccelerator(ctx, &globalaccelerator.CreateAcceleratorInput{
		Name: aws.String("rt-accelerator"), IdempotencyToken: aws.String("rt-ga"), Enabled: aws.Bool(false),
		IpAddressType: gatypes.IpAddressTypeDualStack,
		Tags:          []gatypes.Tag{{Key: aws.String("env"), Value: aws.String("prod")}},
	})
	if err != nil {
		return nil, err
	}

	arn := acc.Accelerator.AcceleratorArn

	if _, err := c.UpdateAcceleratorAttributes(ctx, &globalaccelerator.UpdateAcceleratorAttributesInput{
		AcceleratorArn: arn, FlowLogsEnabled: aws.Bool(true),
		FlowLogsS3Bucket: aws.String("rt-flow-logs"), FlowLogsS3Prefix: aws.String("ga/"),
	}); err != nil {
		return nil, err
	}

	lis, err := c.CreateListener(ctx, &globalaccelerator.CreateListenerInput{
		AcceleratorArn: arn, IdempotencyToken: aws.String("rt-ga-listener"),
		Protocol: gatypes.ProtocolTcp, ClientAffinity: gatypes.ClientAffinitySourceIp,
		PortRanges: []gatypes.PortRange{{FromPort: aws.Int32(443), ToPort: aws.Int32(444)}},
	})
	if err != nil {
		return nil, err
	}

	if _, err := c.CreateEndpointGroup(ctx, &globalaccelerator.CreateEndpointGroupInput{
		ListenerArn: lis.Listener.ListenerArn, IdempotencyToken: aws.String("rt-ga-group"),
		EndpointGroupRegion: aws.String("eu-west-1"), TrafficDialPercentage: aws.Float32(40),
		HealthCheckProtocol: gatypes.HealthCheckProtocolHttp, HealthCheckPath: aws.String("/healthz"),
		HealthCheckPort: aws.Int32(8080), HealthCheckIntervalSeconds: aws.Int32(10), ThresholdCount: aws.Int32(5),
		PortOverrides: []gatypes.PortOverride{{ListenerPort: aws.Int32(443), EndpointPort: aws.Int32(8443)}},
	}); err != nil {
		return nil, err
	}

	return servetest.Ref{"arn": aws.ToString(arn), "listener": aws.ToString(lis.Listener.ListenerArn)}, nil
}

// gaWant is what gaCreate wrote, as gaRead reports it.
func gaWant() servetest.Observed {
	return servetest.Observed{
		"accelerator.Accelerator.Name":                         `"rt-accelerator"`,
		"accelerator.Accelerator.Enabled":                      `false`,
		"accelerator.Accelerator.IpAddressType":                `"DUAL_STACK"`,
		"attributes.AcceleratorAttributes.FlowLogsEnabled":     `true`,
		"attributes.AcceleratorAttributes.FlowLogsS3Bucket":    `"rt-flow-logs"`,
		"attributes.AcceleratorAttributes.FlowLogsS3Prefix":    `"ga/"`,
		"groups.EndpointGroups.0.EndpointGroupRegion":          `"eu-west-1"`,
		"groups.EndpointGroups.0.HealthCheckIntervalSeconds":   `10`,
		"groups.EndpointGroups.0.HealthCheckPath":              `"/healthz"`,
		"groups.EndpointGroups.0.HealthCheckPort":              `8080`,
		"groups.EndpointGroups.0.PortOverrides.0.EndpointPort": `8443`,
		"groups.EndpointGroups.0.ThresholdCount":               `5`,
		"groups.EndpointGroups.0.TrafficDialPercentage":        `40`,
		"listeners.Listeners.0.ClientAffinity":                 `"SOURCE_IP"`,
		"listeners.Listeners.0.PortRanges.0.ToPort":            `444`,
		"tags.Tags.0.Key":   `"env"`,
		"tags.Tags.0.Value": `"prod"`,
	}
}

func gaRead(ctx context.Context, e *servetest.Env, r servetest.Ref) (servetest.Observed, error) {
	c := globalaccelerator.NewFromConfig(awsRowConfig(e))
	arn := aws.String(r["arn"])
	obs := servetest.Observed{}

	if err := seen(obs, "accelerator")(c.DescribeAccelerator(ctx, &globalaccelerator.DescribeAcceleratorInput{
		AcceleratorArn: arn,
	})); err != nil {
		return nil, notFound(err, "AcceleratorNotFoundException")
	}

	return obs, errors.Join(
		seen(obs, "attributes")(c.DescribeAcceleratorAttributes(ctx,
			&globalaccelerator.DescribeAcceleratorAttributesInput{AcceleratorArn: arn})),
		seen(obs, "listeners")(c.ListListeners(ctx, &globalaccelerator.ListListenersInput{AcceleratorArn: arn})),
		seen(obs, "groups")(c.ListEndpointGroups(ctx, &globalaccelerator.ListEndpointGroupsInput{
			ListenerArn: aws.String(r["listener"]),
		})),
		seen(obs, "tags")(c.ListTagsForResource(ctx, &globalaccelerator.ListTagsForResourceInput{ResourceArn: arn})),
	)
}

func r53ZoneCreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	c := route53.NewFromConfig(awsRowConfig(e))

	zone, err := c.CreateHostedZone(ctx, &route53.CreateHostedZoneInput{
		Name: aws.String("rt.example.com"), CallerReference: aws.String("rt-zone"),
		HostedZoneConfig: &r53types.HostedZoneConfig{Comment: aws.String("round trip")},
	})
	if err != nil {
		return nil, err
	}

	hc, err := c.CreateHealthCheck(ctx, &route53.CreateHealthCheckInput{
		CallerReference: aws.String("rt-hc"),
		HealthCheckConfig: &r53types.HealthCheckConfig{
			Type: r53types.HealthCheckTypeHttps, FullyQualifiedDomainName: aws.String("www.rt.example.com"),
			ResourcePath: aws.String("/healthz"), Port: aws.Int32(8443), RequestInterval: aws.Int32(10),
			FailureThreshold: aws.Int32(5), MeasureLatency: aws.Bool(true),
		},
	})
	if err != nil {
		return nil, err
	}

	zoneID := zone.HostedZone.Id

	if _, err := c.ChangeResourceRecordSets(ctx, &route53.ChangeResourceRecordSetsInput{
		HostedZoneId: zoneID,
		ChangeBatch: &r53types.ChangeBatch{Changes: []r53types.Change{
			{Action: r53types.ChangeActionCreate, ResourceRecordSet: &r53types.ResourceRecordSet{
				Name: aws.String("www.rt.example.com"), Type: r53types.RRTypeA, TTL: aws.Int64(120),
				SetIdentifier: aws.String("blue"), Weight: aws.Int64(70), HealthCheckId: hc.HealthCheck.Id,
				ResourceRecords: []r53types.ResourceRecord{{Value: aws.String("192.0.2.10")}, {Value: aws.String("192.0.2.11")}},
			}},
			{Action: r53types.ChangeActionCreate, ResourceRecordSet: &r53types.ResourceRecordSet{
				Name: aws.String("alias.rt.example.com"), Type: r53types.RRTypeA,
				AliasTarget: &r53types.AliasTarget{
					HostedZoneId: aws.String("Z35SXDOTRQ7X7K"), DNSName: aws.String("rt-alb.us-east-1.elb.amazonaws.com."),
					EvaluateTargetHealth: true,
				},
			}},
		}},
	}); err != nil {
		return nil, err
	}

	ref := servetest.Ref{"zone": aws.ToString(zoneID), "healthcheck": aws.ToString(hc.HealthCheck.Id)}

	_, err = c.ChangeTagsForResource(ctx, &route53.ChangeTagsForResourceInput{
		ResourceType: r53types.TagResourceTypeHealthcheck, ResourceId: hc.HealthCheck.Id,
		AddTags: []r53types.Tag{{Key: aws.String("Name"), Value: aws.String("rt-hc")}},
	})

	return ref, err
}

// r53ZoneWant is what r53ZoneCreate wrote, as r53ZoneRead reports it. The
// records are sorted by name, so the alias comes first.
func r53ZoneWant() servetest.Observed {
	return servetest.Observed{
		"zone.HostedZone.Name":                                            `"rt.example.com."`,
		"zone.HostedZone.CallerReference":                                 `"rt-zone"`,
		"zone.HostedZone.Config.Comment":                                  `"round trip"`,
		"record.alias.rt.example.com. A.AliasTarget.DNSName":              `"rt-alb.us-east-1.elb.amazonaws.com."`,
		"record.alias.rt.example.com. A.AliasTarget.EvaluateTargetHealth": `true`,
		"record.www.rt.example.com. A.ResourceRecords.1.Value":            `"192.0.2.11"`,
		"record.www.rt.example.com. A.SetIdentifier":                      `"blue"`,
		"record.www.rt.example.com. A.TTL":                                `120`,
		"record.www.rt.example.com. A.Weight":                             `70`,
		"healthcheck.HealthCheck.CallerReference":                         `"rt-hc"`,
		"healthcheck.HealthCheck.HealthCheckConfig.FailureThreshold":      `5`,
		"healthcheck.HealthCheck.HealthCheckConfig.MeasureLatency":        `true`,
		"healthcheck.HealthCheck.HealthCheckConfig.Port":                  `8443`,
		"healthcheck.HealthCheck.HealthCheckConfig.ResourcePath":          `"/healthz"`,
		"tags.ResourceTagSet.Tags.0.Value":                                `"rt-hc"`,
	}
}

func r53ZoneRead(ctx context.Context, e *servetest.Env, r servetest.Ref) (servetest.Observed, error) {
	c := route53.NewFromConfig(awsRowConfig(e))
	obs := servetest.Observed{}

	if err := seen(obs, "zone")(c.GetHostedZone(ctx, &route53.GetHostedZoneInput{Id: aws.String(r["zone"])})); err != nil {
		return nil, notFound(err, "NoSuchHostedZone")
	}

	recs, err := c.ListResourceRecordSets(ctx, &route53.ListResourceRecordSetsInput{HostedZoneId: aws.String(r["zone"])})
	if err != nil {
		return nil, err
	}

	for i := range recs.ResourceRecordSets {
		rec := &recs.ResourceRecordSets[i]
		if err := observe(obs, "record."+aws.ToString(rec.Name)+" "+string(rec.Type), rec); err != nil {
			return nil, err
		}
	}

	return obs, errors.Join(
		seen(obs, "healthcheck")(c.GetHealthCheck(ctx, &route53.GetHealthCheckInput{HealthCheckId: aws.String(r["healthcheck"])})),
		seen(obs, "tags")(c.ListTagsForResource(ctx, &route53.ListTagsForResourceInput{
			ResourceType: r53types.TagResourceTypeHealthcheck, ResourceId: aws.String(r["healthcheck"]),
		})),
	)
}

func r53RuleCreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	c := route53resolver.NewFromConfig(awsRowConfig(e))

	vpc, subnets, err := awsRowNetwork(ctx, e, "10.31")
	if err != nil {
		return nil, err
	}

	ep, err := c.CreateResolverEndpoint(ctx, &route53resolver.CreateResolverEndpointInput{
		CreatorRequestId: aws.String("rt-endpoint"), Name: aws.String("rt-outbound"),
		Direction: r53rtypes.ResolverEndpointDirectionOutbound, SecurityGroupIds: []string{"sg-0123456789abcdef0"},
		IpAddresses: []r53rtypes.IpAddressRequest{{SubnetId: aws.String(subnets[0])}, {SubnetId: aws.String(subnets[1])}},
	})
	if err != nil {
		return nil, err
	}

	rule, err := c.CreateResolverRule(ctx, &route53resolver.CreateResolverRuleInput{
		CreatorRequestId: aws.String("rt-rule"), Name: aws.String("rt-forward"), DomainName: aws.String("corp.example.com."),
		RuleType: r53rtypes.RuleTypeOptionForward, ResolverEndpointId: ep.ResolverEndpoint.Id,
		TargetIps: []r53rtypes.TargetAddress{{Ip: aws.String("10.200.0.53"), Port: aws.Int32(5353)}},
		Tags:      []r53rtypes.Tag{{Key: aws.String("env"), Value: aws.String("prod")}},
	})
	if err != nil {
		return nil, err
	}

	if _, err := c.AssociateResolverRule(ctx, &route53resolver.AssociateResolverRuleInput{
		ResolverRuleId: rule.ResolverRule.Id, VPCId: aws.String(vpc), Name: aws.String("rt-association"),
	}); err != nil {
		return nil, err
	}

	return servetest.Ref{
		"rule": aws.ToString(rule.ResolverRule.Id), "arn": aws.ToString(rule.ResolverRule.Arn),
		"endpoint": aws.ToString(ep.ResolverEndpoint.Id),
	}, nil
}

// r53RuleWant is what r53RuleCreate wrote, as r53RuleRead reports it.
func r53RuleWant() servetest.Observed {
	return servetest.Observed{
		"rule.ResolverRule.CreatorRequestId":           `"rt-rule"`,
		"rule.ResolverRule.DomainName":                 `"corp.example.com."`,
		"rule.ResolverRule.Name":                       `"rt-forward"`,
		"rule.ResolverRule.TargetIps.0.Ip":             `"10.200.0.53"`,
		"rule.ResolverRule.TargetIps.0.Port":           `5353`,
		"associations.ResolverRuleAssociations.0.Name": `"rt-association"`,
		"endpoint.ResolverEndpoint.Direction":          `"OUTBOUND"`,
		"endpoint.ResolverEndpoint.IpAddressCount":     `2`,
		"endpoint.ResolverEndpoint.SecurityGroupIds.0": `"sg-0123456789abcdef0"`,
		"tags.Tags.0.Value":                            `"prod"`,
	}
}

func r53RuleRead(ctx context.Context, e *servetest.Env, r servetest.Ref) (servetest.Observed, error) {
	c := route53resolver.NewFromConfig(awsRowConfig(e))
	rule := aws.String(r["rule"])
	obs := servetest.Observed{}

	if err := seen(obs, "rule")(c.GetResolverRule(ctx, &route53resolver.GetResolverRuleInput{ResolverRuleId: rule})); err != nil {
		return nil, notFound(err, "ResourceNotFoundException")
	}

	return obs, errors.Join(
		seen(obs, "associations")(c.ListResolverRuleAssociations(ctx, &route53resolver.ListResolverRuleAssociationsInput{
			Filters: []r53rtypes.Filter{{Name: aws.String("ResolverRuleId"), Values: []string{r["rule"]}}},
		})),
		seen(obs, "endpoint")(c.GetResolverEndpoint(ctx, &route53resolver.GetResolverEndpointInput{
			ResolverEndpointId: aws.String(r["endpoint"]),
		})),
		seen(obs, "tags")(c.ListTagsForResource(ctx, &route53resolver.ListTagsForResourceInput{ResourceArn: aws.String(r["arn"])})),
	)
}

func acmCertCreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	c := acm.NewFromConfig(awsRowConfig(e))

	out, err := c.RequestCertificate(ctx, &acm.RequestCertificateInput{
		DomainName: aws.String("rt.example.com"), SubjectAlternativeNames: []string{"rt.example.com", "*.rt.example.com"},
		ValidationMethod: acmtypes.ValidationMethodDns, KeyAlgorithm: acmtypes.KeyAlgorithmEcPrime256v1,
		IdempotencyToken: aws.String("rtacm"),
		Options: &acmtypes.CertificateOptions{
			CertificateTransparencyLoggingPreference: acmtypes.CertificateTransparencyLoggingPreferenceDisabled,
		},
		Tags: []acmtypes.Tag{{Key: aws.String("env"), Value: aws.String("prod")}},
	})
	if err != nil {
		return nil, err
	}

	if _, err := c.PutAccountConfiguration(ctx, &acm.PutAccountConfigurationInput{
		IdempotencyToken: aws.String("rtacmcfg"), ExpiryEvents: &acmtypes.ExpiryEventsConfiguration{DaysBeforeExpiry: aws.Int32(20)},
	}); err != nil {
		return nil, err
	}

	return servetest.Ref{"arn": aws.ToString(out.CertificateArn)}, nil
}

// acmCertWant is what acmCertCreate wrote, as acmCertRead reports it.
func acmCertWant() servetest.Observed {
	return servetest.Observed{
		"cert.Certificate.DomainName":                                       `"rt.example.com"`,
		"cert.Certificate.KeyAlgorithm":                                     `"EC_prime256v1"`,
		"cert.Certificate.SubjectAlternativeNames.1":                        `"*.rt.example.com"`,
		"cert.Certificate.Options.CertificateTransparencyLoggingPreference": `"DISABLED"`,
		"account.ExpiryEvents.DaysBeforeExpiry":                             `20`,
		"tags.Tags.0.Key":                                                   `"env"`,
		"tags.Tags.0.Value":                                                 `"prod"`,
	}
}

// acmCertRead also reads the PEM body: the generated key pair and serial must
// not change.
func acmCertRead(ctx context.Context, e *servetest.Env, r servetest.Ref) (servetest.Observed, error) {
	c := acm.NewFromConfig(awsRowConfig(e))
	arn := aws.String(r["arn"])
	obs := servetest.Observed{}

	if err := seen(obs, "cert")(c.DescribeCertificate(ctx, &acm.DescribeCertificateInput{CertificateArn: arn})); err != nil {
		return nil, notFound(err, "ResourceNotFoundException")
	}

	return obs, errors.Join(
		seen(obs, "pem")(c.GetCertificate(ctx, &acm.GetCertificateInput{CertificateArn: arn})),
		seen(obs, "account")(c.GetAccountConfiguration(ctx, &acm.GetAccountConfigurationInput{})),
		seen(obs, "tags")(c.ListTagsForCertificate(ctx, &acm.ListTagsForCertificateInput{CertificateArn: arn})),
	)
}

func elbCreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	c := elb.NewFromConfig(awsRowConfig(e))

	vpc, subnets, err := awsRowNetwork(ctx, e, "10.32")
	if err != nil {
		return nil, err
	}

	lb, err := c.CreateLoadBalancer(ctx, &elb.CreateLoadBalancerInput{
		Name: aws.String("rt-alb"), Subnets: subnets, Scheme: elbtypes.LoadBalancerSchemeEnumInternal,
		Tags: []elbtypes.Tag{{Key: aws.String("env"), Value: aws.String("prod")}},
	})
	if err != nil {
		return nil, err
	}

	lbARN := lb.LoadBalancers[0].LoadBalancerArn

	if _, err := c.ModifyLoadBalancerAttributes(ctx, &elb.ModifyLoadBalancerAttributesInput{
		LoadBalancerArn: lbARN,
		Attributes:      []elbtypes.LoadBalancerAttribute{{Key: aws.String("idle_timeout.timeout_seconds"), Value: aws.String("120")}},
	}); err != nil {
		return nil, err
	}

	tg, err := c.CreateTargetGroup(ctx, &elb.CreateTargetGroupInput{
		Name: aws.String("rt-tg"), VpcId: aws.String(vpc), Protocol: elbtypes.ProtocolEnumHttp, Port: aws.Int32(8080),
		TargetType: elbtypes.TargetTypeEnumIp, HealthCheckPath: aws.String("/healthz"), HealthyThresholdCount: aws.Int32(3),
		Matcher: &elbtypes.Matcher{HttpCode: aws.String("200-299")},
	})
	if err != nil {
		return nil, err
	}

	tgARN := tg.TargetGroups[0].TargetGroupArn

	if _, err := c.RegisterTargets(ctx, &elb.RegisterTargetsInput{
		TargetGroupArn: tgARN, Targets: []elbtypes.TargetDescription{{Id: aws.String("10.32.1.10"), Port: aws.Int32(9090)}},
	}); err != nil {
		return nil, err
	}

	lis, err := c.CreateListener(ctx, &elb.CreateListenerInput{
		LoadBalancerArn: lbARN, Protocol: elbtypes.ProtocolEnumHttp, Port: aws.Int32(80),
		DefaultActions: []elbtypes.Action{{
			Type: elbtypes.ActionTypeEnumFixedResponse,
			FixedResponseConfig: &elbtypes.FixedResponseActionConfig{
				StatusCode: aws.String("404"), ContentType: aws.String("text/plain"), MessageBody: aws.String("no route"),
			},
		}},
	})
	if err != nil {
		return nil, err
	}

	lisARN := lis.Listeners[0].ListenerArn

	if _, err := c.CreateRule(ctx, &elb.CreateRuleInput{
		ListenerArn: lisARN, Priority: aws.Int32(10),
		Conditions: []elbtypes.RuleCondition{
			{Field: aws.String("path-pattern"), PathPatternConfig: &elbtypes.PathPatternConditionConfig{Values: []string{"/api/*"}}},
			{Field: aws.String("http-header"), HttpHeaderConfig: &elbtypes.HttpHeaderConditionConfig{
				HttpHeaderName: aws.String("X-Env"), Values: []string{"prod"},
			}},
		},
		Actions: []elbtypes.Action{{Type: elbtypes.ActionTypeEnumForward, TargetGroupArn: tgARN}},
	}); err != nil {
		return nil, err
	}

	return servetest.Ref{
		"lb": aws.ToString(lbARN), "tg": aws.ToString(tgARN), "listener": aws.ToString(lisARN),
	}, nil
}

// elbWant is what elbCreate wrote, as elbRead reports it.
func elbWant() servetest.Observed {
	return servetest.Observed{
		"lb.LoadBalancers.0.LoadBalancerName":                                    `"rt-alb"`,
		"lb.LoadBalancers.0.Scheme":                                              `"internal"`,
		"lb.LoadBalancers.0.AvailabilityZones.1.ZoneName":                        `"us-east-1b"`,
		"attr.idle_timeout.timeout_seconds":                                      "120",
		"tags.TagDescriptions.0.Tags.0.Value":                                    `"prod"`,
		"tg.TargetGroups.0.HealthCheckPath":                                      `"/healthz"`,
		"tg.TargetGroups.0.HealthyThresholdCount":                                `3`,
		"tg.TargetGroups.0.Matcher.HttpCode":                                     `"200-299"`,
		"tg.TargetGroups.0.TargetType":                                           `"ip"`,
		"health.TargetHealthDescriptions.0.Target.Id":                            `"10.32.1.10"`,
		"health.TargetHealthDescriptions.0.Target.Port":                          `9090`,
		"listeners.Listeners.0.DefaultActions.0.FixedResponseConfig.MessageBody": `"no route"`,
		"rules.Rules.0.Priority":                                                 `"10"`,
		"rules.Rules.0.Conditions.0.PathPatternConfig.Values.0":                  `"/api/*"`,
		"rules.Rules.0.Conditions.1.HttpHeaderConfig.HttpHeaderName":             `"X-Env"`,
	}
}

func elbRead(ctx context.Context, e *servetest.Env, r servetest.Ref) (servetest.Observed, error) {
	c := elb.NewFromConfig(awsRowConfig(e))
	obs := servetest.Observed{}

	if err := seen(obs, "lb")(c.DescribeLoadBalancers(ctx, &elb.DescribeLoadBalancersInput{
		LoadBalancerArns: []string{r["lb"]},
	})); err != nil {
		return nil, notFound(err, "LoadBalancerNotFound")
	}

	attrs, err := c.DescribeLoadBalancerAttributes(ctx, &elb.DescribeLoadBalancerAttributesInput{LoadBalancerArn: aws.String(r["lb"])})
	if err != nil {
		return nil, err
	}

	for _, a := range attrs.Attributes {
		obs["attr."+aws.ToString(a.Key)] = aws.ToString(a.Value)
	}

	return obs, errors.Join(
		seen(obs, "tags")(c.DescribeTags(ctx, &elb.DescribeTagsInput{ResourceArns: []string{r["lb"]}})),
		seen(obs, "tg")(c.DescribeTargetGroups(ctx, &elb.DescribeTargetGroupsInput{TargetGroupArns: []string{r["tg"]}})),
		seen(obs, "health")(c.DescribeTargetHealth(ctx, &elb.DescribeTargetHealthInput{TargetGroupArn: aws.String(r["tg"])})),
		seen(obs, "listeners")(c.DescribeListeners(ctx, &elb.DescribeListenersInput{LoadBalancerArn: aws.String(r["lb"])})),
		seen(obs, "rules")(c.DescribeRules(ctx, &elb.DescribeRulesInput{ListenerArn: aws.String(r["listener"])})),
	)
}

const (
	nfwRowGroup    = "rt-rule-group"
	nfwRowPolicy   = "rt-fw-policy"
	nfwRowFirewall = "rt-firewall"
)

func nfwCreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	c := networkfirewall.NewFromConfig(awsRowConfig(e))

	vpc, subnets, err := awsRowNetwork(ctx, e, "10.33")
	if err != nil {
		return nil, err
	}

	group, err := c.CreateRuleGroup(ctx, &networkfirewall.CreateRuleGroupInput{
		RuleGroupName: aws.String(nfwRowGroup), Type: nftypes.RuleGroupTypeStateful, Capacity: aws.Int32(100),
		Description: aws.String("round trip rules"),
		RuleGroup: &nftypes.RuleGroup{RulesSource: &nftypes.RulesSource{RulesSourceList: &nftypes.RulesSourceList{
			GeneratedRulesType: nftypes.GeneratedRulesTypeDenylist, Targets: []string{".bad.example.com"},
			TargetTypes: []nftypes.TargetType{nftypes.TargetTypeTlsSni},
		}}},
		Tags: []nftypes.Tag{{Key: aws.String("env"), Value: aws.String("prod")}},
	})
	if err != nil {
		return nil, err
	}

	policy, err := c.CreateFirewallPolicy(ctx, &networkfirewall.CreateFirewallPolicyInput{
		FirewallPolicyName: aws.String(nfwRowPolicy),
		FirewallPolicy: &nftypes.FirewallPolicy{
			StatelessDefaultActions: []string{"aws:forward_to_sfe"}, StatelessFragmentDefaultActions: []string{"aws:drop"},
			StatefulRuleGroupReferences: []nftypes.StatefulRuleGroupReference{{ResourceArn: group.RuleGroupResponse.RuleGroupArn}},
		},
	})
	if err != nil {
		return nil, err
	}

	if _, err := c.CreateFirewall(ctx, &networkfirewall.CreateFirewallInput{
		FirewallName: aws.String(nfwRowFirewall), FirewallPolicyArn: policy.FirewallPolicyResponse.FirewallPolicyArn,
		VpcId: aws.String(vpc), DeleteProtection: true, Description: aws.String("round trip firewall"),
		SubnetMappings: []nftypes.SubnetMapping{{SubnetId: aws.String(subnets[0])}},
		Tags:           []nftypes.Tag{{Key: aws.String("team"), Value: aws.String("net")}},
	}); err != nil {
		return nil, err
	}

	if _, err := c.UpdateLoggingConfiguration(ctx, &networkfirewall.UpdateLoggingConfigurationInput{
		FirewallName: aws.String(nfwRowFirewall),
		LoggingConfiguration: &nftypes.LoggingConfiguration{LogDestinationConfigs: []nftypes.LogDestinationConfig{{
			LogType: nftypes.LogTypeFlow, LogDestinationType: nftypes.LogDestinationTypeCloudwatchLogs,
			LogDestination: map[string]string{"logGroup": "rt-nfw-logs"},
		}}},
	}); err != nil {
		return nil, err
	}

	return servetest.Ref{"firewall": nfwRowFirewall}, nil
}

// nfwWant is what nfwCreate wrote, as nfwRead reports it.
func nfwWant() servetest.Observed {
	return servetest.Observed{
		"firewall.Firewall.DeleteProtection":                                           `true`,
		"firewall.Firewall.Description":                                                `"round trip firewall"`,
		"firewall.Firewall.Tags.0.Value":                                               `"net"`,
		"group.RuleGroup.RulesSource.RulesSourceList.Targets.0":                        `".bad.example.com"`,
		"group.RuleGroup.RulesSource.RulesSourceList.GeneratedRulesType":               `"DENYLIST"`,
		"group.RuleGroupResponse.Capacity":                                             `100`,
		"group.RuleGroupResponse.Description":                                          `"round trip rules"`,
		"group.RuleGroupResponse.Tags.0.Value":                                         `"prod"`,
		"policy.FirewallPolicy.StatelessFragmentDefaultActions.0":                      `"aws:drop"`,
		"logging.LoggingConfiguration.LogDestinationConfigs.0.LogDestination.logGroup": `"rt-nfw-logs"`,
	}
}

func nfwRead(ctx context.Context, e *servetest.Env, r servetest.Ref) (servetest.Observed, error) {
	c := networkfirewall.NewFromConfig(awsRowConfig(e))
	name := aws.String(r["firewall"])
	obs := servetest.Observed{}

	if err := seen(obs, "firewall")(c.DescribeFirewall(ctx, &networkfirewall.DescribeFirewallInput{FirewallName: name})); err != nil {
		return nil, notFound(err, "ResourceNotFoundException")
	}

	return obs, errors.Join(
		seen(obs, "group")(c.DescribeRuleGroup(ctx, &networkfirewall.DescribeRuleGroupInput{
			RuleGroupName: aws.String(nfwRowGroup), Type: nftypes.RuleGroupTypeStateful,
		})),
		seen(obs, "policy")(c.DescribeFirewallPolicy(ctx, &networkfirewall.DescribeFirewallPolicyInput{
			FirewallPolicyName: aws.String(nfwRowPolicy),
		})),
		seen(obs, "logging")(c.DescribeLoggingConfiguration(ctx, &networkfirewall.DescribeLoggingConfigurationInput{
			FirewallName: name,
		})),
	)
}

func latticeCreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	c := vpclattice.NewFromConfig(awsRowConfig(e))

	network, err := c.CreateServiceNetwork(ctx, &vpclattice.CreateServiceNetworkInput{
		Name: aws.String("rt-network"), AuthType: latticetypes.AuthTypeAwsIam, Tags: map[string]string{"env": "prod"},
	})
	if err != nil {
		return nil, err
	}

	svc, err := c.CreateService(ctx, &vpclattice.CreateServiceInput{
		Name: aws.String("rt-service"), CustomDomainName: aws.String("svc.rt.example.com"),
		AuthType: latticetypes.AuthTypeAwsIam, Tags: map[string]string{"team": "net"},
	})
	if err != nil {
		return nil, err
	}

	if _, err := c.CreateServiceNetworkServiceAssociation(ctx, &vpclattice.CreateServiceNetworkServiceAssociationInput{
		ServiceIdentifier: svc.Id, ServiceNetworkIdentifier: network.Id,
	}); err != nil {
		return nil, err
	}

	lis, err := c.CreateListener(ctx, &vpclattice.CreateListenerInput{
		ServiceIdentifier: svc.Id, Name: aws.String("rt-listener"), Protocol: latticetypes.ListenerProtocolHttp, Port: aws.Int32(8088),
		DefaultAction: &latticetypes.RuleActionMemberFixedResponse{Value: latticetypes.FixedResponseAction{StatusCode: aws.Int32(404)}},
	})
	if err != nil {
		return nil, err
	}

	return servetest.Ref{
		"network": aws.ToString(network.Id), "service": aws.ToString(svc.Id), "serviceArn": aws.ToString(svc.Arn),
		"listener": aws.ToString(lis.Id),
	}, nil
}

// latticeWant is what latticeCreate wrote, as latticeRead reports it.
func latticeWant() servetest.Observed {
	return servetest.Observed{
		"network.Name":                            `"rt-network"`,
		"network.AuthType":                        `"AWS_IAM"`,
		"network.NumberOfAssociatedServices":      `1`,
		"service.Name":                            `"rt-service"`,
		"service.CustomDomainName":                `"svc.rt.example.com"`,
		"listener.Port":                           `8088`,
		"listener.DefaultAction.Value.StatusCode": `404`,
		"associations.Items.0.ServiceNetworkName": `"rt-network"`,
		"tags.Tags.team":                          `"net"`,
	}
}

func latticeRead(ctx context.Context, e *servetest.Env, r servetest.Ref) (servetest.Observed, error) {
	c := vpclattice.NewFromConfig(awsRowConfig(e))
	svc := aws.String(r["service"])
	obs := servetest.Observed{}

	if err := seen(obs, "network")(c.GetServiceNetwork(ctx, &vpclattice.GetServiceNetworkInput{
		ServiceNetworkIdentifier: aws.String(r["network"]),
	})); err != nil {
		return nil, notFound(err, "ResourceNotFoundException")
	}

	return obs, errors.Join(
		seen(obs, "service")(c.GetService(ctx, &vpclattice.GetServiceInput{ServiceIdentifier: svc})),
		seen(obs, "listener")(c.GetListener(ctx, &vpclattice.GetListenerInput{
			ServiceIdentifier: svc, ListenerIdentifier: aws.String(r["listener"]),
		})),
		seen(obs, "associations")(c.ListServiceNetworkServiceAssociations(ctx,
			&vpclattice.ListServiceNetworkServiceAssociationsInput{ServiceIdentifier: svc})),
		seen(obs, "tags")(c.ListTagsForResource(ctx, &vpclattice.ListTagsForResourceInput{ResourceArn: aws.String(r["serviceArn"])})),
	)
}

const (
	wafRowSet = "rt-ip-set"
	wafRowACL = "rt-web-acl"
)

func wafVisibility(metric string) *waftypes.VisibilityConfig {
	return &waftypes.VisibilityConfig{
		CloudWatchMetricsEnabled: true, MetricName: aws.String(metric), SampledRequestsEnabled: false,
	}
}

func wafCreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	c := wafv2.NewFromConfig(awsRowConfig(e))

	set, err := c.CreateIPSet(ctx, &wafv2.CreateIPSetInput{
		Name: aws.String(wafRowSet), Scope: waftypes.ScopeRegional, IPAddressVersion: waftypes.IPAddressVersionIpv4,
		Addresses: []string{"198.51.100.0/24"}, Description: aws.String("blocked range"),
	})
	if err != nil {
		return nil, err
	}

	acl, err := c.CreateWebACL(ctx, &wafv2.CreateWebACLInput{
		Name: aws.String(wafRowACL), Scope: waftypes.ScopeRegional, Description: aws.String("round trip acl"),
		DefaultAction: &waftypes.DefaultAction{Allow: &waftypes.AllowAction{}}, VisibilityConfig: wafVisibility("rtAcl"),
		Rules: []waftypes.Rule{{
			Name: aws.String("block-range"), Priority: 5, Action: &waftypes.RuleAction{Block: &waftypes.BlockAction{}},
			Statement:        &waftypes.Statement{IPSetReferenceStatement: &waftypes.IPSetReferenceStatement{ARN: set.Summary.ARN}},
			VisibilityConfig: wafVisibility("rtBlock"),
		}},
		Tags: []waftypes.Tag{{Key: aws.String("env"), Value: aws.String("prod")}},
	})
	if err != nil {
		return nil, err
	}

	return servetest.Ref{
		"set": aws.ToString(set.Summary.Id), "acl": aws.ToString(acl.Summary.Id), "arn": aws.ToString(acl.Summary.ARN),
	}, nil
}

// wafWant is what wafCreate wrote, as wafRead reports it.
func wafWant() servetest.Observed {
	return servetest.Observed{
		"acl.WebACL.Description":                             `"round trip acl"`,
		"acl.WebACL.Rules.0.Name":                            `"block-range"`,
		"acl.WebACL.Rules.0.Priority":                        `5`,
		"acl.WebACL.Rules.0.VisibilityConfig.MetricName":     `"rtBlock"`,
		"acl.WebACL.VisibilityConfig.SampledRequestsEnabled": `false`,
		"set.IPSet.Addresses.0":                              `"198.51.100.0/24"`,
		"set.IPSet.Description":                              `"blocked range"`,
		"tags.TagInfoForResource.TagList.0.Value":            `"prod"`,
	}
}

// wafRead compares the lock tokens too: a client that read one before the
// round trip updates with it after.
func wafRead(ctx context.Context, e *servetest.Env, r servetest.Ref) (servetest.Observed, error) {
	c := wafv2.NewFromConfig(awsRowConfig(e))
	obs := servetest.Observed{}

	if err := seen(obs, "acl")(c.GetWebACL(ctx, &wafv2.GetWebACLInput{
		Name: aws.String(wafRowACL), Id: aws.String(r["acl"]), Scope: waftypes.ScopeRegional,
	})); err != nil {
		return nil, notFound(err, "WAFNonexistentItemException")
	}

	return obs, errors.Join(
		seen(obs, "set")(c.GetIPSet(ctx, &wafv2.GetIPSetInput{
			Name: aws.String(wafRowSet), Id: aws.String(r["set"]), Scope: waftypes.ScopeRegional,
		})),
		seen(obs, "tags")(c.ListTagsForResource(ctx, &wafv2.ListTagsForResourceInput{ResourceARN: aws.String(r["arn"])})),
	)
}

// wafCheckLockToken still refuses a stale lock token after the round trip.
func wafCheckLockToken(ctx context.Context, e *servetest.Env, r servetest.Ref) error {
	_, err := wafv2.NewFromConfig(awsRowConfig(e)).UpdateIPSet(ctx, &wafv2.UpdateIPSetInput{
		Name: aws.String(wafRowSet), Id: aws.String(r["set"]), Scope: waftypes.ScopeRegional,
		Addresses: []string{"203.0.113.0/24"}, LockToken: aws.String("00000000-0000-0000-0000-000000000000"),
	})
	if code := apiCodeOf(err); code != "WAFOptimisticLockException" {
		return fmt.Errorf("%w: update with a stale lock token: %q (%v), want WAFOptimisticLockException", errMismatch, code, err)
	}

	return nil
}

const (
	locRowIndex      = "rt-index"
	locRowCollection = "rt-geofences"
)

// locClient sends to the listener's own host: the SDK would put "cp.places."
// in front of it.
func locClient(e *servetest.Env) *location.Client {
	return location.NewFromConfig(awsRowConfig(e), func(o *location.Options) {
		o.APIOptions = append(o.APIOptions, noHostPrefix)
	})
}

func locCreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	c := locClient(e)

	if _, err := c.CreatePlaceIndex(ctx, &location.CreatePlaceIndexInput{
		IndexName: aws.String(locRowIndex), DataSource: aws.String("Here"), Description: aws.String("round trip index"),
		DataSourceConfiguration: &loctypes.DataSourceConfiguration{IntendedUse: loctypes.IntendedUse("Storage")},
		Tags:                    map[string]string{"env": "prod"},
	}); err != nil {
		return nil, err
	}

	if _, err := c.CreateGeofenceCollection(ctx, &location.CreateGeofenceCollectionInput{
		CollectionName: aws.String(locRowCollection), Description: aws.String("round trip fences"),
		KmsKeyId: aws.String("alias/rt-geo"), Tags: map[string]string{"team": "maps"},
	}); err != nil {
		return nil, err
	}

	return servetest.Ref{"index": locRowIndex, "collection": locRowCollection}, nil
}

// locWant is what locCreate wrote, as locRead reports it.
func locWant() servetest.Observed {
	return servetest.Observed{
		"index.DataSource":                          `"Here"`,
		"index.Description":                         `"round trip index"`,
		"index.DataSourceConfiguration.IntendedUse": `"Storage"`,
		"index.Tags.env":                            `"prod"`,
		"collection.Description":                    `"round trip fences"`,
		"collection.KmsKeyId":                       `"alias/rt-geo"`,
		"collection.Tags.team":                      `"maps"`,
	}
}

func locRead(ctx context.Context, e *servetest.Env, r servetest.Ref) (servetest.Observed, error) {
	c := locClient(e)
	obs := servetest.Observed{}

	if err := seen(obs, "index")(c.DescribePlaceIndex(ctx, &location.DescribePlaceIndexInput{
		IndexName: aws.String(r["index"]),
	})); err != nil {
		return nil, notFound(err, "ResourceNotFoundException")
	}

	return obs, seen(obs, "collection")(c.DescribeGeofenceCollection(ctx, &location.DescribeGeofenceCollectionInput{
		CollectionName: aws.String(r["collection"]),
	}))
}
