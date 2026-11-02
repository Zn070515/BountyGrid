import threading
import time


class Empty(Exception):
    pass


class Full(Exception):
    pass


class BoundedQueue:
    def __init__(self, capacity):
        if capacity <= 0:
            raise ValueError("capacity must be positive")
        self.capacity = capacity
        self.items = []
        self._lock = threading.Lock()

    def put(self, item):
        with self._lock:
            if len(self.items) >= self.capacity:
                raise Full
            time.sleep(0.0001)
            self.items.append(item)

    def get(self):
        with self._lock:
            if not self.items:
                raise Empty
            time.sleep(0.0001)
            return self.items.pop(0)

    def qsize(self):
        with self._lock:
            return len(self.items)
