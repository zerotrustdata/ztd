Saved from: https://opentelemetry.io/docs/concepts/sampling/
Retrieved: 2026-12-14
Copyright: The OpenTelemetry Authors (CNCF). License: CC BY 4.0.
Excerpt: Sampling (Terminology, Why sampling?, When to sample, When not to sample)

# Sampling

Learn about sampling and the different sampling options available in OpenTelemetry.

With [traces](https://opentelemetry.io/docs/concepts/signals/traces/), you can observe requests as they
move from one service to another in a distributed system. Tracing is highly
practical for both high-level and in-depth analysis of systems.

However, if the large majority of your requests are successful and finish with
acceptable latency and no errors, you do not need 100% of your traces to
meaningfully observe your applications and systems. You just need the right
sampling.

![Illustration shows that not all data needs to be traced, and that a sample of data is sufficient.](https://opentelemetry.io/docs/concepts/sampling/traces-venn-diagram.svg)

## Terminology

It’s important to use consistent terminology when discussing sampling. A trace
or span is considered “sampled” or “not sampled”:

- **Sampled**: A trace or span is processed and exported. Because it is chosen
by the sampler as a representative of the population, it is considered
“sampled”.
- **Not sampled**: A trace or span is not processed or exported. Because it is
not chosen by the sampler, it is considered “not sampled”.

Sometimes, the definitions of these terms get mixed up. You might find someone
states that they are “sampling out data” or that data not processed or exported
is considered “sampled”. These are incorrect statements.

## Why sampling?

Sampling is one of the most effective ways to reduce the costs of observability
without losing visibility. Although there are other ways to lower costs, such as
filtering or aggregating data, these other methods do not adhere to the concept
of representativeness, which is crucial when performing in-depth analysis of
application or system behavior.

Representativeness is the principle that a smaller group can accurately
represent a larger group. Additionally, representativeness can be mathematically
verified, meaning that you can have high confidence that a smaller sample of
data accurately represents the larger group.

Additionally, the more data you generate, the less data you actually need to
have a representative sample. For high-volume systems, it is quite common for a
sampling rate of 1% or lower to very accurately represent the other 99% of data.

### When to sample

Consider sampling if you meet any of the following criteria:

- You generate 1000 or more traces per second.
- Most of your trace data represents healthy traffic with little variation in
data.
- You have some common criteria, like errors or high latency, that usually means
something is wrong.
- You have domain-specific criteria you can use to determine relevant data
beyond errors and latency.
- You can describe some common rules that determine if data should be sampled or
dropped.
- You have a way to tell your services apart, so that high- and low-volume
services are sampled differently.
- You have the ability to route unsampled data (for “just in case” scenarios) to
low-cost storage systems.

Finally, consider your overall budget. If you have limited budget for
observability, but can afford to spend time to effectively sample, then sampling
can generally be worth it.

### When not to sample

Sampling might not be appropriate for you. You might want to avoid sampling if
you meet any of the following criteria:

- You generate very little data (tens of small traces per second or lower).
- You only use observability data in aggregate, and can thus pre-aggregate data.
- You are bound by circumstances such as regulation that prohibit dropping data
(and cannot route unsampled data to low-cost storage).

Finally, consider the following three costs associated with sampling:

1. The direct cost of compute to effectively sample data, such as a tail
sampling proxy.
2. The indirect engineering cost of maintaining effective sampling methodologies
as more applications, systems, and data are involved.
3. The indirect opportunity cost of missing critical information with
ineffective sampling techniques.

Sampling, while effective at reducing observability costs, might introduce other
unexpected costs if not performed well. It could be cheaper to allocate more
resources for observability instead, either with a vendor or compute when
self-hosting, depending on your observability backend, the nature of your data,
and your attempts to sample effectively.
