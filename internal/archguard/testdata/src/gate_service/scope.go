// archguard:path server/aws/scope.go
package aws

import "github.com/stackshy/cloudemu/v2/server"

func resolve(c *server.Call, body struct{ Service string }) string {
	if svc := c.Route.Service; svc == "dynamodb" { // want
		return "body"
	}

	return body.Service
}

func refuse(service string) int {
	switch service { // want
	case "compute":
		return 1
	}

	return 0
}
