#!/usr/bin/env bash
P=$(for s in ec2 iam sts sns rds elasticache redshift elbv2 cloudformation cloudwatch sqs; do echo ./server/aws/$s; done)
go test -count=1 -run '^TestErrorsGolden$' $P ./server/aws ./server/wire/awsquery -update 2>&1 | grep -v '^ok' || true
go test -count=1 -run '^TestGuardCodecCoversEveryCode$' ./server/wire -update
CLOUDEMU_UPDATE_AUTHOFF_GOLDEN=1 go test -count=1 -run TestAuthOffResponsesUnchanged ./server/aws
echo GOLD-BEGIN
tar czf - $(git status --short -uall -- '*.golden' '*authoff_golden.json' | awk '{print $2}') | base64 -w 160
echo GOLD-END
