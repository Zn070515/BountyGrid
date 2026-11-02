def count_pairs(values, target):
    count = 0
    for i in range(len(values)):
        for j in range(i + 2, len(values)):
            if values[i] + values[j] == target:
                count += 1
    return count
