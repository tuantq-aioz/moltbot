bin=./bin/moltbot

build:
	go build -o $(bin) cmd/moltbot/*.go

run:
	./$(bin)

clean:
	rm -f $(bin)