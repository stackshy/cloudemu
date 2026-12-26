go test -count=1 -run "Routing|RoutesNeed" ./internal/servetest
go test -count=1 -run TestGuardEveryRouteNeedsAuth ./server/serverkit
