package com.baiz.capture;

import java.util.concurrent.CountDownLatch;
import java.util.concurrent.TimeUnit;
import java.util.concurrent.atomic.AtomicInteger;

public final class EventDispatcherTest {
    public static void main(String[] args) throws Exception {
        AtomicInteger dropped = new AtomicInteger();
        EventDispatcher dispatcher = new EventDispatcher(1, 2, () -> dropped.incrementAndGet());
        CountDownLatch packetStarted = new CountDownLatch(1);
        CountDownLatch unblockPacket = new CountDownLatch(1);
        CountDownLatch tlsReply = new CountDownLatch(1);
        CountDownLatch heartbeat = new CountDownLatch(1);
        try {
            dispatcher.execute("packet", () -> {
                packetStarted.countDown();
                try { unblockPacket.await(); } catch (InterruptedException ignored) { }
            });
            if (!packetStarted.await(2, TimeUnit.SECONDS)) throw new AssertionError("packet worker did not start");
            dispatcher.execute("packet", () -> { }); // Fill the packet queue.
            dispatcher.execute("packet", () -> { }); // Rejected packet is counted.
            dispatcher.execute("tls_check", () -> tlsReply.countDown());
            dispatcher.execute("status", () -> heartbeat.countDown());
            if (!tlsReply.await(2, TimeUnit.SECONDS) || !heartbeat.await(2, TimeUnit.SECONDS)) {
                throw new AssertionError("packet backlog starved trust reply or heartbeat");
            }
            if (dropped.get() != 1) throw new AssertionError("control event was dropped");
            System.out.println("TLS replies and heartbeats survive packet queue saturation");
        } finally {
            unblockPacket.countDown();
            dispatcher.shutdown();
        }
    }
}
