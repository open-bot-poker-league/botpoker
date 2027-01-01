// pybot.c runs a Python bot for botpoker: CPython in a WASI reactor
// that speaks the bot module contract. The bot is /data/bot.py; its
// act(state) returns (kind, to). The standard library is /data/stdlib.zip.
#include <Python.h>
#include <stdint.h>
#include <string.h>

#define EXPORT(name) __attribute__((export_name(name)))
#define BUFFER_SIZE (64 << 10)
#define ERR_BIT ((uint64_t)1 << 63)
#define MAX_RAND 4096

static uint8_t buffer[BUFFER_SIZE];
static PyObject *act;

__attribute__((import_module("bot"), import_name("rand")))
int32_t host_rand(uint64_t *dst, int32_t n);

// botrand.draw(n) is the next n numbers of the State's Rand, as a list
// of ints below 2**64. It works only inside act.
static PyObject *draw(PyObject *self, PyObject *arg) {
	static uint64_t got[MAX_RAND];
	long n = PyLong_AsLong(arg);
	if (n == -1 && PyErr_Occurred()) return NULL;
	if (n < 0 || n > MAX_RAND) return PyErr_Format(PyExc_ValueError, "draw: n must be 0 to %d", MAX_RAND);
	if (host_rand(got, (int32_t)n) != 0)
		return PyErr_Format(PyExc_RuntimeError, "draw: no Rand outside act");
	PyObject *l = PyList_New(n);
	for (long i = 0; l && i < n; i++) {
		PyObject *x = PyLong_FromUnsignedLongLong(got[i]);
		if (!x) { Py_CLEAR(l); break; }
		PyList_SET_ITEM(l, i, x);
	}
	return l;
}

static PyMethodDef botrand_methods[] = {{"draw", draw, METH_O, NULL}, {NULL}};
static struct PyModuleDef botrand_module = {PyModuleDef_HEAD_INIT, "botrand", NULL, 0, botrand_methods};
static PyObject *botrand_init(void) { return PyModule_Create(&botrand_module); }

EXPORT("bot_abi") int32_t bot_abi(void) { return 2; }
EXPORT("bot_buffer") uint8_t *bot_buffer(void) { return buffer; }

static uint64_t fail_msg(const char *m) {
	size_t n = strlen(m);
	if (n > BUFFER_SIZE) n = BUFFER_SIZE;
	memcpy(buffer, m, n);
	return ERR_BIT | (uint32_t)n;
}

// fail_py turns the pending Python exception into an error reply.
static uint64_t fail_py(void) {
	PyObject *e = PyErr_GetRaisedException();
	PyObject *s = e ? PyUnicode_FromFormat("%s: %S", Py_TYPE(e)->tp_name, e) : NULL;
	const char *m = s ? PyUnicode_AsUTF8(s) : NULL;
	uint64_t r = fail_msg(m ? m : "python: an error with no message");
	Py_XDECREF(s);
	Py_XDECREF(e);
	PyErr_Clear();
	return r;
}

EXPORT("bot_start") uint64_t bot_start(void) {
	if (PyImport_AppendInittab("botrand", botrand_init) < 0) return fail_msg("python: no room for botrand");
	PyConfig c;
	PyConfig_InitIsolatedConfig(&c);
	c.site_import = 0;
	c.write_bytecode = 0;
	c.install_signal_handlers = 0;
	c.module_search_paths_set = 1;
	PyStatus st = PyWideStringList_Append(&c.module_search_paths, L"/data");
	if (!PyStatus_Exception(st))
		st = PyWideStringList_Append(&c.module_search_paths, L"/data/stdlib.zip");
	if (!PyStatus_Exception(st))
		st = PyConfig_SetString(&c, &c.home, L"/data");
	if (!PyStatus_Exception(st))
		st = Py_InitializeFromConfig(&c);
	PyConfig_Clear(&c);
	if (PyStatus_Exception(st)) return fail_msg(st.err_msg ? st.err_msg : "python: initialization failed");
	PyObject *m = PyImport_ImportModule("bot");
	if (!m) return fail_py();
	act = PyObject_GetAttrString(m, "act");
	Py_DECREF(m);
	if (!act) return fail_py();
	return 0;
}

EXPORT("bot_act") uint64_t bot_act(int32_t n) {
	if (!act) return fail_msg("python: act before start");
	if (n < 0 || n > BUFFER_SIZE) return fail_msg("python: a state that does not fit the buffer");
	PyObject *b = PyBytes_FromStringAndSize((const char *)buffer, n);
	if (!b) return fail_py();
	PyObject *r = PyObject_CallOneArg(act, b);
	Py_DECREF(b);
	if (!r) return fail_py();
	if (!PyTuple_Check(r)) {
		Py_DECREF(r);
		return fail_msg("python: act must return (kind, to)");
	}
	long kind, to;
	int ok = PyArg_ParseTuple(r, "ll", &kind, &to);
	Py_DECREF(r);
	if (!ok) return fail_py();
	if (kind < 0 || kind > 3) return fail_msg("python: act returned a kind that is not 0 to 3");
	return (uint64_t)(uint32_t)kind << 32 | (uint32_t)to;
}
