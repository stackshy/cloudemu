// archguard:path server/aws/from_provider.go
package drivers

type Drivers struct {
	Region string
	Clock  any
}

type provider struct {
	Region string
	Clock  any
}

func DriversFrom(p *provider) Drivers {
	if p.Region == "" {
		return Drivers{Region: "us-east-1"} // want
	}

	return Drivers{Region: p.Region, Clock: p.Clock}
}
