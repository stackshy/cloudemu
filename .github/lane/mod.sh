for m in . contrib/*/; do (cd $m && [ ! -f go.mod ] || go mod download); done
