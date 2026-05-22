import org.springframework.boot.actuate.health.Health;
import org.springframework.boot.actuate.health.HealthIndicator;
import org.springframework.stereotype.Component;

import java.nio.file.Files;
import java.nio.file.Path;

@Component("drain")
public class DrainHealthIndicator implements HealthIndicator {
    private final Path drainFlag = Path.of(System.getProperty("app.drain.flag", "/opt/apps/myapp/run/drain.flag"));

    @Override
    public Health health() {
        if (Files.exists(drainFlag)) {
            return Health.outOfService().withDetail("reason", "draining").build();
        }
        return Health.up().build();
    }
}
