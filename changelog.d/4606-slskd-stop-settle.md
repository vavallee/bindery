### Fixed
- **A slow Soulseek search that Bindery has to stop no longer risks showing no results.** After stopping the search in slskd, Bindery now waits up to 3 seconds for slskd to finish it and attach what peers sent, then reads the results. A search that slskd had already finished is not delayed. A hung slskd can add up to 3 more seconds to the wait.
