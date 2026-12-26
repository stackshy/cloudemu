go test -count=1 -v -run 'TestResetKeepsDatabasesOfFreshSet|TestResetCallsResetEngine' ./server/serverkit
cd contrib/server && go test -count=1 -v -run TestFailedRestoreKeepsEngineData .
