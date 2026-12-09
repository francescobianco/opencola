.PHONY: run build clean install

PREFIX ?= $(HOME)/.local
BINDIR ?= $(PREFIX)/bin

run: clean build
	./opencola

build:
	go build -o opencola .

install: build
	install -d $(BINDIR)
	install -m 0755 opencola $(BINDIR)/opencola
	@echo "installed $(BINDIR)/opencola"

clean:
	rm -f opencola

push:
	git add .
	git commit -m "Update" || true
	git push
