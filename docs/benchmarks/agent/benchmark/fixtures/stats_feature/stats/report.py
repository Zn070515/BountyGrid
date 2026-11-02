from .core import mean, median, stdev


def summary(values):
    return {
        "mean": mean(values),
        "median": median(values),
        "stdev": stdev(values),
        "n": len(values),
    }
