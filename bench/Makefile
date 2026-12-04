PY ?= python3

.PHONY: bench quick direct report clean

bench:
	$(PY) run.py all

quick:
	$(PY) run.py all --quick

direct:
	$(PY) run.py all --configs 1

report:
	$(PY) run.py report

clean:
	rm -rf bin results
