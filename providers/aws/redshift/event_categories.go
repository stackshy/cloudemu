package redshift

import (
	"context"
	"slices"

	rdbdriver "github.com/stackshy/cloudemu/v2/services/relationaldb/driver"
)

// eventInfo is one entry of the Redshift event catalog.
type eventInfo struct {
	id, category, severity, description string
}

// eventSource is the events of one source type.
type eventSource struct {
	sourceType string
	events     []eventInfo
}

// eventCatalog holds events from the Redshift event notification reference, in
// the order DescribeEventCategories lists them. It is the one place that gives
// an event its source type, category and severity. The parameter group,
// security group and snapshot lists are complete. The cluster and scheduled
// action lists cover the lifecycle cloudemu models, not every published event.
//
//nolint:gochecknoglobals // static lookup table
var eventCatalog = []eventSource{
	{sourceCluster, []eventInfo{
		{"REDSHIFT-EVENT-1000", categoryConfiguration, severityInfo, "The parameter group [parameter group name] was updated at [time]. " +
			restartToApplyStaticText},
		{evClusterParameterGroup, categoryConfiguration, severityInfo,
			"Your Amazon Redshift cluster [cluster name] was modified to use parameter group [parameter group name] at [time]."},
		{evClusterCreated, categoryManagement, severityInfo,
			"Your Amazon Redshift cluster: [cluster name] has been created and is ready for use."},
		{evClusterDeleted, categoryManagement, severityInfo,
			"Your Amazon Redshift cluster [cluster name] was deleted at [time]. A final snapshot [was / was not] saved."},
		{evClusterVPCGroups, categoryManagement, severityInfo, "VPC security groups for cluster [cluster name] updated at [time in UTC]."},
		{"REDSHIFT-EVENT-2003", categoryManagement, severityInfo, "Maintenance started on cluster [cluster name] at [time in UTC]."},
		{"REDSHIFT-EVENT-2004", categoryManagement, severityInfo, "Maintenance on cluster [cluster name] completed at [time in UTC]."},
		{evResizeStarted, categoryManagement, severityInfo,
			"Cluster [cluster name] resize started at [time in UTC]. Cluster is in read-only mode."},
		{evRestoreStarted, categoryManagement, severityInfo, "Your restore operation to create a new Amazon Redshift cluster [cluster name] " +
			"snapshot [snapshot name] was started at [time]. To monitor restore progress, please visit the AWS Management Console."},
		{evClusterRenamed, categoryManagement, severityInfo, "Your Amazon Redshift cluster [cluster name] was renamed at [time]."},
		{evClusterTrack, categoryManagement, severityInfo,
			"Your Amazon Redshift cluster [cluster name]'s track has been modified from [from track] to [to track]."},
		{"REDSHIFT-EVENT-2025", categoryPending, severityInfo, "Your database for cluster [cluster name] will be updated between [start time] " +
			"and [end time]. Your cluster will not be accessible. Plan accordingly."},
		{evClusterRebooted, categoryMonitoring, severityInfo, "Your Amazon Redshift cluster [cluster name] was rebooted at [time]."},
		{evResizeDone, categoryMonitoring, severityInfo, "The resize for your Amazon Redshift cluster [cluster name] is complete and " +
			"your cluster is available for reads and writes. The resize was initiated at [time] and took [hours] hours to complete."},
		{evRestoreDone, categoryMonitoring, severityInfo,
			"Amazon Redshift cluster [cluster name] was successfully created from snapshot [snapshot name] and is available for use."},
		{evElasticResizeStarted, categoryManagement, severityInfo, "Elastic resize for Amazon Redshift cluster '[cluster name]' started at " +
			"[time]. We will hold the database connections during resize. Some queries and connections may be terminated or " +
			"timed out during this operation."},
		{evElasticResizeDone, categoryMonitoring, severityInfo, "The elastic resize for Amazon Redshift cluster '[cluster name]' completed " +
			"at [time]. The cluster is now available for read and write operations while we transfer data. Some queries may " +
			"take longer to finish until data transfer is complete."},
		{evPauseStarted, categoryMonitoring, severityInfo, "The cluster [cluster name] pause operation started at [UTC time]. Pause Started"},
		{evPauseDone, categoryMonitoring, severityInfo, "Amazon Redshift cluster [cluster name] was successfully paused at [UTC time]."},
		{evClusterPort, categoryConfiguration, severityInfo, "The port of Amazon Redshift cluster [cluster name] modified successfully."},
		{evCredentialsUpdated, categorySecurity, severityInfo,
			"Your admin credentials for your Amazon Redshift cluster: [cluster name] were updated at [time]."},
		{"REDSHIFT-EVENT-4001", categorySecurity, severityInfo, "The security group [security group name] was modified at [time]. " +
			"The changes will take place for all associated clusters automatically."},
	}},
	{sourceParameterGroup, []eventInfo{
		{evParameterUpdated, categoryConfiguration, severityInfo,
			"The parameter [parameter name] was updated from [value] to [value] at [time]."},
		{evParameterGroupCreated, categoryConfiguration, severityInfo, "Cluster parameter group [group name] was created."},
		{evParameterGroupDeleted, categoryConfiguration, severityInfo, "Cluster parameter group [group name] was deleted."},
		{evParameterGroupUpdated, categoryConfiguration, severityInfo, "Cluster parameter group [name] was updated at [time]. " +
			restartToApplyStaticText},
	}},
	{sourceSecurityGroup, []eventInfo{
		{evSecurityGroupCreated, categorySecurity, severityInfo, "Cluster security group [group name] was created."},
		{evSecurityGroupDeleted, categorySecurity, severityInfo, "Cluster security group [group name] was deleted."},
		{evSecurityGroupModified, categorySecurity, severityInfo, "Cluster security group [group name] was changed at [time]. " +
			"Changes will be automatically applied to all associated clusters."},
	}},
	{sourceClusterSnapshot, []eventInfo{
		{evSnapshotStarted, categoryManagement, severityInfo, "A user snapshot [snapshot name] for Amazon Redshift Cluster [cluster name] " +
			"started at [time]. To monitor snapshot progress, please visit the AWS Management Console."},
		{"REDSHIFT-EVENT-2010", categoryManagement, severityInfo,
			"The user snapshot [snapshot name] for your Amazon Redshift cluster [cluster name] " +
				"was cancelled at [time]."}, //nolint:misspell // verbatim AWS text
		{evSnapshotDeleted, categoryManagement, severityInfo,
			"The user snapshot [snapshot name] for Amazon Redshift cluster [cluster name] was deleted at [time]."},
		{evFinalSnapshotStarted, categoryManagement, severityInfo,
			"The final snapshot [snapshot name] for Amazon Redshift cluster [cluster name] was started at [time]."},
		{evSnapshotDone, categoryMonitoring, severityInfo,
			"The user snapshot [snapshot name] for your Amazon Redshift cluster [cluster name] completed successfully at [time]."},
		{evFinalSnapshotDone, categoryMonitoring, severityInfo,
			"The final snapshot [name] for Amazon Redshift cluster [name] completed successfully at [time]."},
		{"REDSHIFT-EVENT-3006", categoryMonitoring, severityInfo,
			"The final snapshot [snapshot name] for Amazon Redshift cluster [cluster name] " +
				"was cancelled at [time]."}, //nolint:misspell // verbatim AWS text
		{"REDSHIFT-EVENT-3502", categoryMonitoring, severityError, "The final snapshot [snapshot name] for Amazon Redshift cluster " +
			"[cluster name] failed at [time]. The team is investigating the issue. " +
			"Please visit the AWS Management Console to retry the operation."},
		{"REDSHIFT-EVENT-3503", categoryMonitoring, severityError, "The user snapshot [snapshot name] for your Amazon Redshift cluster " +
			"[cluster name] failed at [time]. The team is investigating the issue. " +
			"Please visit the AWS Management Console to retry the operation."},
	}},
	{sourceScheduledAction, []eventInfo{
		{evScheduledCreated, categoryManagement, severityInfo, "The scheduled action [scheduled action name] was created at [time in UTC]. " +
			"The first invocation is scheduled at [time in UTC]."},
		{evScheduledSucceeded, categoryMonitoring, severityInfo,
			"The scheduled action [scheduled action name] at [time in UTC] finished with 'SUCCEEDED' status."},
		{evScheduledModified, categoryManagement, severityInfo, "The scheduled action [scheduled action name] was modified at [time in UTC]. " +
			"The first invocation is scheduled at [time in UTC]."},
		{evScheduledDeleted, categoryManagement, severityInfo,
			"The scheduled action [scheduled action name] was deleted at [time in UTC]."},
		{evScheduledFailed, categoryMonitoring, severityError,
			"The scheduled action [scheduled action name] at [time in UTC] finished with 'FAILED' status."},
	}},
}

// ListEventCategories returns the event catalog, or the part of it for one
// source type. An unknown source type has no events.
func (*Mock) ListEventCategories(_ context.Context, sourceType string) ([]rdbdriver.RedshiftEventCategories, error) {
	out := make([]rdbdriver.RedshiftEventCategories, 0, len(eventCatalog))

	for _, src := range eventCatalog {
		if sourceType != "" && sourceType != src.sourceType {
			continue
		}

		events := make([]rdbdriver.RedshiftEventInfo, 0, len(src.events))
		for _, e := range src.events {
			events = append(events, rdbdriver.RedshiftEventInfo{
				EventID: e.id, EventCategories: []string{e.category}, Description: e.description, Severity: e.severity,
			})
		}

		out = append(out, rdbdriver.RedshiftEventCategories{SourceType: src.sourceType, Events: events})
	}

	return out, nil
}

// findEvent returns the first event of the catalog that match accepts, and its
// source type.
func findEvent(match func(eventInfo) bool) (sourceType string, info eventInfo, ok bool) {
	for _, src := range eventCatalog {
		if i := slices.IndexFunc(src.events, match); i >= 0 {
			return src.sourceType, src.events[i], true
		}
	}

	return "", eventInfo{}, false
}

func isEventSourceType(name string) bool {
	return slices.ContainsFunc(eventCatalog, func(s eventSource) bool { return s.sourceType == name })
}

func isEventCategory(name string) bool {
	_, _, ok := findEvent(func(e eventInfo) bool { return e.category == name })

	return ok
}

func isEventSeverity(name string) bool {
	_, _, ok := findEvent(func(e eventInfo) bool { return e.severity == name })

	return ok
}
