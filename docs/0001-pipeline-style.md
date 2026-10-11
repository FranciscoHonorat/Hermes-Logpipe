# Pipeline style with pure filters and state at the endpoints

status: draft
date: 2024-06-10

## Context

In this approach, the pipeline is composed of pure filters that do not maintain any state. The state is maintained at the endpoints of the pipeline, which are responsible for reading from and writing to external sources. This design allows for a clear separation of concerns, making the pipeline easier to understand, test, and maintain. This Project is a local log processor for Linux, written in Go, that reads logs from the system, understands what happened, and notifies the user. The pipeline style allows for real-time monitoring and daily summaries of logs.

