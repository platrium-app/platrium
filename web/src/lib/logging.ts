import log from 'loglevel';

const configured = new WeakSet<log.Logger>();

/**
 * Creates a tagged logger with debug level enabled by default.
 */
export function createLogger(tag: string): log.Logger {
    const logger = log.getLogger(tag);

    if (!configured.has(logger)) {
        logger.setLevel("debug"); // Enable debug logs

        // Inject prefix into logger
        const originalFactory = logger.methodFactory;
        logger.methodFactory = function (methodName, logLevel, loggerName) {
            const rawMethod = originalFactory(methodName, logLevel, loggerName);
            return function (...args: unknown[]) {
                rawMethod(`[${String(loggerName)}]`, ...args);
            };
        };

        // Re-apply the log level to bind the new method factory
        logger.setLevel(logger.getLevel());
        configured.add(logger);
    }

    return logger;
}
