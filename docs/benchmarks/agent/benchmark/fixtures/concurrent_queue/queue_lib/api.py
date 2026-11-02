import threading
import time

from .queue import BoundedQueue, Empty, Full


def stress_check():
    capacity = 4
    items_per_thread = 500
    producers = 4
    consumers = 4
    queue = BoundedQueue(capacity)
    errors = [0]
    consumed = [0]
    max_size = [0]
    lock = threading.Lock()
    barrier = threading.Barrier(producers + consumers)

    def producer():
        barrier.wait()
        for item in range(items_per_thread):
            while True:
                try:
                    queue.put(item)
                    with lock:
                        max_size[0] = max(max_size[0], queue.qsize())
                    break
                except Full:
                    time.sleep(0)

    def consumer():
        barrier.wait()
        for _ in range(items_per_thread):
            while True:
                try:
                    queue.get()
                    break
                except Empty:
                    time.sleep(0)
                except Exception:
                    with lock:
                        errors[0] += 1
                    break
            with lock:
                consumed[0] += 1

    threads = [threading.Thread(target=producer) for _ in range(producers)]
    threads += [threading.Thread(target=consumer) for _ in range(consumers)]
    for thread in threads:
        thread.start()
    for thread in threads:
        thread.join()
    ok = (consumed[0] == producers * items_per_thread
          and errors[0] == 0 and max_size[0] <= capacity
          and queue.qsize() == 0)
    return {"ok": ok}
