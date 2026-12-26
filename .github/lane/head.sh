go test -count=60 -run TestGuardRestoreHasNoSideEffects ./persist
go test -count=1 -run TestGuard ./persist
