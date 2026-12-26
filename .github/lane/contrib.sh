for m in server realengine terraform testcontainers dockerengine; do (cd contrib/$m && go build ./... && go vet ./... && echo $m ok) || exit 1; done
