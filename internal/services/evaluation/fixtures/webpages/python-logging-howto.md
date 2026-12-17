Saved from: https://docs.python.org/3/howto/logging.html
Retrieved: 2026-12-14
Copyright: (c) 2001 Python Software Foundation. License: Python Software Foundation License Version 2.
Excerpt: Logging guide, Basic Logging Tutorial through "When to use logging"

# Logging guide

This page contains tutorial information. For links to reference information and a
logging cookbook, please see [Other resources](https://docs.python.org/3/howto/logging.html#tutorial-ref-links).

## Basic Logging Tutorial

Logging is a means of tracking events that happen when some software runs. The
software’s developer adds logging calls to their code to indicate that certain
events have occurred. An event is described by a descriptive message which can
optionally contain variable data (i.e. data that is potentially different for
each occurrence of the event). Events also have an importance which the
developer ascribes to the event; the importance can also be called the _level_
or _severity_.

### When to use logging

You can access logging functionality by creating a logger via `logger =
logging.getLogger(__name__)`, and then calling the logger’s [`debug()`](https://docs.python.org/3/library/logging.html#logging.Logger.debug "logging.Logger.debug"),
[`info()`](https://docs.python.org/3/library/logging.html#logging.Logger.info "logging.Logger.info"), [`warning()`](https://docs.python.org/3/library/logging.html#logging.Logger.warning "logging.Logger.warning"), [`error()`](https://docs.python.org/3/library/logging.html#logging.Logger.error "logging.Logger.error") and
[`critical()`](https://docs.python.org/3/library/logging.html#logging.Logger.critical "logging.Logger.critical") methods. To determine when to use logging, and to see
which logger methods to use when, see the table below. It states, for each of a
set of common tasks, the best tool to use for that task.

| Task you want to perform | The best tool for the task |
| --- | --- |
| Display console output for ordinary<br>usage of a command line script or<br>program | [`print()`](https://docs.python.org/3/builtins/functions.html#print "print") |
| Report events that occur during<br>normal operation of a program (e.g.<br>for status monitoring or fault<br>investigation) | A logger’s [`info()`](https://docs.python.org/3/library/logging.html#logging.Logger.info "logging.Logger.info") (or<br>[`debug()`](https://docs.python.org/3/library/logging.html#logging.Logger.debug "logging.Logger.debug") method for very<br>detailed output for diagnostic<br>purposes) |
| Issue a warning regarding a<br>particular runtime event | [`warnings.warn()`](https://docs.python.org/3/library/warnings.html#warnings.warn "warnings.warn") in library<br>code if the issue is avoidable and<br>the client application should be<br>modified to eliminate the warning<br>A logger’s [`warning()`](https://docs.python.org/3/library/logging.html#logging.Logger.warning "logging.Logger.warning")<br>method if there is nothing the client<br>application can do about the<br>situation, but the event should still<br>be noted |
| Report an error regarding a<br>particular runtime event | Raise an exception |
| Report suppression of an error<br>without raising an exception (e.g.<br>error handler in a long-running<br>server process) | A logger’s [`error()`](https://docs.python.org/3/library/logging.html#logging.Logger.error "logging.Logger.error"),<br>[`exception()`](https://docs.python.org/3/library/logging.html#logging.Logger.exception "logging.Logger.exception") or<br>[`critical()`](https://docs.python.org/3/library/logging.html#logging.Logger.critical "logging.Logger.critical") method as<br>appropriate for the specific error<br>and application domain |

The logger methods are named after the level or severity of the events
they are used to track. The standard levels and their applicability are
described below (in increasing order of severity):

| Level | When it’s used |
| --- | --- |
| `DEBUG` | Detailed information, typically of interest<br>only when diagnosing problems. |
| `INFO` | Confirmation that things are working as<br>expected. |
| `WARNING` | An indication that something unexpected<br>happened, or indicative of some problem in<br>the near future (e.g. ‘disk space low’).<br>The software is still working as expected. |
| `ERROR` | Due to a more serious problem, the software<br>has not been able to perform some function. |
| `CRITICAL` | A serious error, indicating that the program<br>itself may be unable to continue running. |

The default level is `WARNING`, which means that only events of this severity and higher
will be tracked, unless the logging package is configured to do otherwise.

Events that are tracked can be handled in different ways. The simplest way of
handling tracked events is to print them to the console. Another common way
is to write them to a disk file.
