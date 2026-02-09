.PHONY: mobile-android mobile-android-debug clean-mobile help

# Android mobile library build targets

# Build Android AAR for release
mobile-android:
	@echo "Building EdgeVPN Android AAR (release)..."
	@if ! command -v gomobile &> /dev/null; then \
		echo "Error: gomobile not found. Installing..."; \
		go install golang.org/x/mobile/cmd/gomobile@latest; \
		gomobile init; \
	fi
	@mkdir -p ../../app/libs
	gomobile bind -target=android -androidapi=24 -ldflags="-checklinkname=0" -o ../../app/libs/edgevpn.aar -v ./cmd/mobile
	@echo "AAR built successfully: ../../app/libs/edgevpn.aar"

# Build Android AAR with debug symbols
mobile-android-debug:
	@echo "Building EdgeVPN Android AAR (debug)..."
	@if ! command -v gomobile &> /dev/null; then \
		echo "Error: gomobile not found. Installing..."; \
		go install golang.org/x/mobile/cmd/gomobile@latest; \
		gomobile init; \
	fi
	@mkdir -p ../../app/libs
	gomobile bind -target=android -androidapi=24 -gcflags="all=-N -l" -ldflags="-checklinkname=0" -o ../../app/libs/edgevpn.aar -v ./cmd/mobile
	@echo "Debug AAR built successfully: ../../app/libs/edgevpn.aar"

# Clean mobile build artifacts
clean-mobile:
	@echo "Cleaning mobile build artifacts..."
	@rm -f ../../app/libs/edgevpn.aar
	@rm -f ../../app/libs/edgevpn-sources.jar
	@echo "Clean complete"

# Show help
help:
	@echo "EdgeVPN Mobile Build Targets:"
	@echo "  make mobile-android         - Build release AAR for Android"
	@echo "  make mobile-android-debug   - Build debug AAR for Android"
	@echo "  make clean-mobile           - Clean mobile build artifacts"
	@echo ""
	@echo "Requirements:"
	@echo "  - Go 1.21 or later"
	@echo "  - gomobile (will be installed automatically if missing)"
	@echo "  - Android SDK with API level 24+"
	@echo ""
	@echo "After building, the AAR will be in: ../../app/libs/edgevpn.aar"

# Default target
.DEFAULT_GOAL := help
