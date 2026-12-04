package com.hackathon.retail.config;

import jakarta.servlet.FilterChain;
import jakarta.servlet.ReadListener;
import jakarta.servlet.ServletException;
import jakarta.servlet.ServletInputStream;
import jakarta.servlet.http.HttpServletRequest;
import jakarta.servlet.http.HttpServletRequestWrapper;
import jakarta.servlet.http.HttpServletResponse;
import org.springframework.web.filter.OncePerRequestFilter;
import java.io.BufferedReader;
import java.io.IOException;
import java.io.InputStreamReader;
import java.nio.charset.StandardCharsets;
import java.util.Locale;

public final class JsonBodyLimitFilter extends OncePerRequestFilter {
    public static final class PayloadTooLarge extends IOException {}
    private final int maxBytes;
    public JsonBodyLimitFilter(int maxBytes) { this.maxBytes = maxBytes; }

    @Override protected boolean shouldNotFilter(HttpServletRequest request) {
        String type = request.getContentType();
        if (type == null) return true;
        type = type.split(";", 2)[0].trim().toLowerCase(Locale.ROOT);
        return !type.equals("application/json") && !type.endsWith("+json");
    }

    @Override protected void doFilterInternal(HttpServletRequest request, HttpServletResponse response,
            FilterChain chain) throws ServletException, IOException {
        if (request.getContentLengthLong() > maxBytes) {
            reject(response); return;
        }
        HttpServletRequest wrapped = new HttpServletRequestWrapper(request) {
            private ServletInputStream limited;
            @Override public ServletInputStream getInputStream() throws IOException {
                if (limited == null) {
                    ServletInputStream delegate = request.getInputStream();
                    limited = new ServletInputStream() {
                        private long count;
                        @Override public int read() throws IOException {
                            int value = delegate.read();
                            if (value >= 0 && ++count > maxBytes) throw new PayloadTooLarge();
                            return value;
                        }
                        @Override public int read(byte[] bytes, int offset, int length) throws IOException {
                            int received = delegate.read(bytes, offset, Math.min(length, (int) (maxBytes - count + 1)));
                            if (received > 0 && (count += received) > maxBytes) throw new PayloadTooLarge();
                            return received;
                        }
                        @Override public boolean isFinished() { return delegate.isFinished(); }
                        @Override public boolean isReady() { return delegate.isReady(); }
                        @Override public void setReadListener(ReadListener listener) { delegate.setReadListener(listener); }
                    };
                }
                return limited;
            }
            @Override public BufferedReader getReader() throws IOException {
                return new BufferedReader(new InputStreamReader(getInputStream(), StandardCharsets.UTF_8));
            }
        };
        try { chain.doFilter(wrapped, response); }
        catch (PayloadTooLarge tooLarge) { reject(response); }
    }

    public static void reject(HttpServletResponse response) throws IOException {
        JsonResponses.error(response, 413, null, "JSON request body exceeds the configured size limit");
    }
}
