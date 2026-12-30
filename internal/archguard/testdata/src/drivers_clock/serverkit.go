// archguard:path server/serverkit/fixture.go
package drivers

import awsserver "github.com/stackshy/cloudemu/v2/server/aws"

func build() awsserver.Drivers {
	d := awsserver.Drivers{Region: "us-east-1"} // want

	return d
}

func fromProvider() awsserver.Drivers { return awsserver.DriversFrom(nil) }
