Saved from: https://nginx.org/en/docs/http/ngx_http_limit_req_module.html
Retrieved: 2026-12-14
Copyright: Copyright (C) 2002-2026 Igor Sysoev; Copyright (C) 2011-2026 Nginx, Inc. License: 2-clause BSD License.
Excerpt: Module ngx_http_limit_req_module (overview, Example Configuration, limit_req through limit_req_status)

## Module ngx\_http\_limit\_req\_module

|     |
| --- |
| [Example Configuration](https://nginx.org/en/docs/http/ngx_http_limit_req_module.html#example)<br>[Directives](https://nginx.org/en/docs/http/ngx_http_limit_req_module.html#directives)<br>[limit\_req](https://nginx.org/en/docs/http/ngx_http_limit_req_module.html#limit_req)<br>[limit\_req\_dry\_run](https://nginx.org/en/docs/http/ngx_http_limit_req_module.html#limit_req_dry_run)<br>[limit\_req\_log\_level](https://nginx.org/en/docs/http/ngx_http_limit_req_module.html#limit_req_log_level)<br>[limit\_req\_status](https://nginx.org/en/docs/http/ngx_http_limit_req_module.html#limit_req_status)<br>[limit\_req\_zone](https://nginx.org/en/docs/http/ngx_http_limit_req_module.html#limit_req_zone)<br>[Embedded Variables](https://nginx.org/en/docs/http/ngx_http_limit_req_module.html#variables) |

The `ngx_http_limit_req_module` module (0.7.21) is used
to limit the request processing rate per a defined key,
in particular, the processing rate of requests coming
from a single IP address.
The limitation is done using the “leaky bucket” method.

#### Example Configuration

> ```
> http {
>     limit_req_zone $binary_remote_addr zone=one:10m rate=1r/s;
>
>     ...
>
>     server {
>
>         ...
>
>         location /search/ {
>             limit_req zone=one burst=5;
>         }
> ```

#### Directives

| Syntax: | `limit_req<br>    zone=name<br>    [burst=number]<br>    [nodelay |<br>     delay=number];` |
| Default: | — |
| Context: | `http`, `server`, `location` |

Sets the shared memory zone
and the maximum burst size of requests.
If the requests rate exceeds the rate configured for a zone,
their processing is delayed such that requests are processed
at a defined rate.
Excessive requests are delayed until their number exceeds the
maximum burst size
in which case the request is terminated with an
[error](https://nginx.org/en/docs/http/ngx_http_limit_req_module.html#limit_req_status).
By default, the maximum burst size is equal to zero.
For example, the directives

> ```
> limit_req_zone $binary_remote_addr zone=one:10m rate=1r/s;
>
> server {
>     location /search/ {
>         limit_req zone=one burst=5;
>     }
> ```


allow not more than 1 request per second at an average,
with bursts not exceeding 5 requests.

If delaying of excessive requests while requests are being limited is not
desired, the parameter `nodelay` should be used:

> ```
> limit_req zone=one burst=5 nodelay;
> ```

The `delay` parameter (1.15.7) specifies a limit
at which excessive requests become delayed.
Default value is zero, i.e. all excessive requests are delayed.

There could be several `limit_req` directives.
For example, the following configuration will limit the processing rate
of requests coming from a single IP address and, at the same time,
the request processing rate by the virtual server:

> ```
> limit_req_zone $binary_remote_addr zone=perip:10m rate=1r/s;
> limit_req_zone $server_name zone=perserver:10m rate=10r/s;
>
> server {
>     ...
>     limit_req zone=perip burst=5 nodelay;
>     limit_req zone=perserver burst=10;
> }
> ```

These directives are inherited from the previous configuration level
if and only if there are no `limit_req` directives
defined on the current level.

| Syntax: | `limit_req_dry_run on | off;` |
| Default: | ```<br>limit_req_dry_run off;<br>``` |
| Context: | `http`, `server`, `location` |

This directive appeared in version 1.17.1.


Enables the dry run mode.
In this mode, requests processing rate is not limited, however,
in the shared memory zone, the number of excessive requests is accounted
as usual.

| Syntax: | `limit_req_log_level<br>info |<br>notice |<br>warn |<br>error;` |
| Default: | ```<br>limit_req_log_level error;<br>``` |
| Context: | `http`, `server`, `location` |

This directive appeared in version 0.8.18.


Sets the desired logging level
for cases when the server refuses to process requests
due to rate exceeding,
or delays request processing.
Logging level for delays is one point less than for refusals; for example,
if “`limit_req_log_level notice`” is specified,
delays are logged with the `info` level.

| Syntax: | `limit_req_status code;` |
| Default: | ```<br>limit_req_status 503;<br>``` |
| Context: | `http`, `server`, `location` |

This directive appeared in version 1.3.15.


Sets the status code to return in response to rejected requests.
