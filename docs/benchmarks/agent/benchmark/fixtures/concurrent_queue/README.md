# Concurrent queue fixture

`BoundedQueue` is used by several producer and consumer threads. The
single-thread behavior is correct: `put` raises `Full`, `get` raises `Empty`,
and `qsize` reports the current size.

Under concurrency the implementation is not safe: two threads can pass the
same guard and both mutate the list. Keep the public API and make the queue
thread-safe. `queue_lib.api.stress_check` starts four producers and four
consumers behind a barrier and returns `{"consumed": ..., "errors": ...}`;
the hidden probe requires 4000 consumed items and zero errors.
