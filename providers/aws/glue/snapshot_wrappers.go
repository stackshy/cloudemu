package glue

import "github.com/stackshy/cloudemu/v2/services/glue/driver"

// getGlueX reads the exported record out of an *xData wrapper under its lock;
// buildGlueX is the inverse, wrapping a restored record in a fresh *xData. They
// are the field maps snapshotWrapped/restoreWrapped drive, kept together so a
// reviewer can confirm every store round-trips without loss. Builders take a
// pointer to avoid copying heavy driver values by value.

func getGlueDB(d *databaseData) driver.Database {
	return d.db
}

func getGluePart(d *partitionData) driver.Partition {
	return d.part
}

func getGlueUDF(d *udfData) driver.UserDefinedFunction {
	return d.fn
}

func getGlueConn(d *connectionData) driver.Connection {
	return d.conn
}

func getGlueCatalog(d *catalogData) driver.Catalog {
	return d.cat
}

func getGlueCrawler(d *crawlerData) crawlerDataSnapshot {
	return crawlerDataSnapshot{Crawler: d.crawler, CancelableUntil: d.cancelableUntil, RunStartedAt: d.runStartedAt}
}

func getGlueClassifier(d *classifierData) driver.Classifier {
	return d.classifier
}

func getGlueJob(d *jobData) driver.Job {
	return d.job
}

func getGlueJobRun(d *jobRunData) driver.JobRun {
	return d.run
}

func getGlueTrigger(d *triggerData) driver.Trigger {
	return d.trigger
}

func getGlueWorkflow(d *workflowData) driver.Workflow {
	return d.workflow
}

func getGlueWorkflowRun(d *workflowRunData) driver.WorkflowRun {
	return d.run
}

func getGlueBlueprint(d *blueprintData) driver.Blueprint {
	return d.blueprint
}

func getGlueBlueprintRun(d *blueprintRunData) driver.BlueprintRun {
	return d.run
}

func getGlueSecConfig(d *secConfigData) driver.SecurityConfiguration {
	return d.sc
}

func getGlueRegistry(d *registryData) driver.Registry {
	return d.registry
}

func getGlueDevEndpoint(d *devEndpointData) driver.DevEndpoint {
	return d.endpoint
}

func getGlueTable(d *tableData) tableDataSnapshot {
	return tableDataSnapshot{Table: d.table, Versions: d.versions, NextVer: d.nextVer}
}

func getGlueSchema(d *schemaData) schemaDataSnapshot {
	return schemaDataSnapshot{Schema: d.schema, Versions: d.versions}
}

func buildGlueDB(v *driver.Database) *databaseData { return &databaseData{db: *v} }

func buildGluePart(v *driver.Partition) *partitionData { return &partitionData{part: *v} }

func buildGlueUDF(v *driver.UserDefinedFunction) *udfData { return &udfData{fn: *v} }

func buildGlueConn(v *driver.Connection) *connectionData { return &connectionData{conn: *v} }

func buildGlueCatalog(v *driver.Catalog) *catalogData { return &catalogData{cat: *v} }

func buildGlueCrawler(v *crawlerDataSnapshot) *crawlerData {
	return &crawlerData{crawler: v.Crawler, cancelableUntil: v.CancelableUntil, runStartedAt: v.RunStartedAt}
}

func buildGlueClassifier(v *driver.Classifier) *classifierData {
	return &classifierData{classifier: *v}
}

func buildGlueJob(v *driver.Job) *jobData { return &jobData{job: *v} }

func buildGlueJobRun(v *driver.JobRun) *jobRunData { return &jobRunData{run: *v} }

func buildGlueTrigger(v *driver.Trigger) *triggerData { return &triggerData{trigger: *v} }

func buildGlueWorkflow(v *driver.Workflow) *workflowData { return &workflowData{workflow: *v} }

func buildGlueWorkflowRun(v *driver.WorkflowRun) *workflowRunData { return &workflowRunData{run: *v} }

func buildGlueBlueprint(v *driver.Blueprint) *blueprintData { return &blueprintData{blueprint: *v} }

func buildGlueBlueprintRun(v *driver.BlueprintRun) *blueprintRunData {
	return &blueprintRunData{run: *v}
}

func buildGlueSecConfig(v *driver.SecurityConfiguration) *secConfigData {
	return &secConfigData{sc: *v}
}

func buildGlueRegistry(v *driver.Registry) *registryData { return &registryData{registry: *v} }

func buildGlueDevEndpoint(v *driver.DevEndpoint) *devEndpointData {
	return &devEndpointData{endpoint: *v}
}

func buildGlueTable(v *tableDataSnapshot) *tableData {
	return &tableData{table: v.Table, versions: v.Versions, nextVer: v.NextVer}
}

func buildGlueSchema(v *schemaDataSnapshot) *schemaData {
	return &schemaData{schema: v.Schema, versions: v.Versions}
}
