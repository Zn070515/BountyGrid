import unittest

from queue_lib.queue import BoundedQueue, Empty, Full


class TestQueue(unittest.TestCase):
    def test_put_get(self):
        queue = BoundedQueue(2)
        queue.put("a")
        self.assertEqual(queue.get(), "a")

    def test_full(self):
        queue = BoundedQueue(1)
        queue.put("a")
        with self.assertRaises(Full):
            queue.put("b")

    def test_empty(self):
        with self.assertRaises(Empty):
            BoundedQueue(1).get()

    def test_size(self):
        queue = BoundedQueue(3)
        queue.put(1)
        queue.put(2)
        self.assertEqual(queue.qsize(), 2)


if __name__ == "__main__":
    unittest.main()
