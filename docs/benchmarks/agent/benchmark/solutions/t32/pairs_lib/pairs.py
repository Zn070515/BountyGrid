from collections import Counter


def count_pairs(values, target):
    frequency = Counter(values)
    count = 0
    for value in frequency:
        other = target - value
        if other not in frequency:
            continue
        if value == other:
            count += frequency[value] * (frequency[value] - 1) // 2
        elif value < other:
            count += frequency[value] * frequency[other]
    return count
