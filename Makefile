VERSION ?= 1.0.0
BUILD := $(abspath build)

.PHONY: test windows installer resources
test:
	go vet ./... && go test ./...
windows:
	CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build -trimpath -ldflags "-H=windowsgui" -o build/serein.exe ./cmd/serein
installer: windows
	packaging/licences.sh > build/Licences.txt
	makensis -V2 -WX -DVERSION=$(VERSION) -DFROM=$(BUILD) -DICON=$(CURDIR)/cmd/serein/windows/serein.ico -DOUTFILE=$(BUILD)/Serein-Setup.exe packaging/serein.nsi
resources:
	cd cmd/serein/windows && x86_64-w64-mingw32-windres -O coff -o ../rsrc_windows_amd64.syso serein.rc
