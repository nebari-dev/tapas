package oci

import "time"

// SetTimeout bounds each of c's operations to d, for tests.
func (c *Client) SetTimeout(d time.Duration) { c.timeout = d }
