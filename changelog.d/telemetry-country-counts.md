### Added
- **Telemetry: installs per country.** The telemetry server now counts pings and active installs per day and per country, using the two-letter code Cloudflare supplies in `CF-IPCountry`. No IP address is read for this or stored, the country is not written to the server's log, and the database does not link a country to an `install_id`. `PRIVACY.md` is updated.
