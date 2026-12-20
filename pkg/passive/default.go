package passive

// DefaultProviders returns the standard provider set. VirusTotal is included
// only when a non-empty API key is supplied (VT_API_KEY environment variable).
func DefaultProviders(vtAPIKey string) []Provider {
	providers := []Provider{
		Wayback{},
		CommonCrawl{},
		OTX{},
	}
	if vtAPIKey != "" {
		providers = append(providers, VirusTotal{APIKey: vtAPIKey})
	}
	return providers
}
