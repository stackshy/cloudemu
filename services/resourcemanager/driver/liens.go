package driver

import "time"

// RestrictionProjectDelete is the operation a lien can block.
const RestrictionProjectDelete = "resourcemanager.projects.delete"

// ReasonProjectHasLien is the reason a project with a lien is not deleted.
const ReasonProjectHasLien = "ProjectHasLien"

// Lien blocks operations on a project until it is deleted.
type Lien struct {
	// Name is "liens/{id}". The service assigns it.
	Name string
	// Parent is "projects/{id or number}" on create. The service keeps and
	// returns the number.
	Parent       string
	Restrictions []string
	Reason       string
	Origin       string
	Created      time.Time
}
