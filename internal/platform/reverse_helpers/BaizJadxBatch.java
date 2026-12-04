import jadx.api.JadxArgs;
import jadx.api.JadxDecompiler;
import jadx.api.JavaClass;
import jadx.api.impl.NoOpCodeCache;
import java.io.File;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;

// One bounded JVM loads the APK once. Only requested classes are decompiled;
// sources are evicted after each class rather than accumulating a full APK.
class BaizJadxBatch {
    public static void main(String[] argv) throws Exception {
        if (argv.length < 3 || argv.length > 34) throw new IllegalArgumentException("1..32 classes required");
        JadxArgs args = new JadxArgs();
        args.setInputFile(new File(argv[0]));
        args.setOutDir(new File(argv[1]));
        args.setSkipResources(true);
        args.setThreadsCount(4);
        args.setCodeCache(NoOpCodeCache.INSTANCE);
        int missing = 0;
        try (JadxDecompiler jadx = new JadxDecompiler(args)) {
            System.out.println("BAIZ_PHASE loading");
            jadx.load();
            int total = argv.length - 2;
            for (int i = 2; i < argv.length; i++) {
                String name = argv[i];
                if (!name.matches("[A-Za-z_$][A-Za-z0-9_$]*(\\.[A-Za-z_$][A-Za-z0-9_$]*)*")) throw new IllegalArgumentException("invalid class");
                JavaClass cls = jadx.searchJavaClassOrItsParentByOrigFullName(name);
                if (cls == null) { System.out.println("BAIZ_MISSING " + name); missing++; }
                else {
                    JavaClass parent = cls.getTopParentClass();
                    String code = parent.getCode();
                    if (code == null || code.isBlank()) { missing++; }
                    else {
                        Path dest = Path.of(argv[1], "sources", name.replace('.', '/') + ".java");
                        Files.createDirectories(dest.getParent());
                        Files.writeString(dest, code, StandardCharsets.UTF_8);
                        System.out.println("BAIZ_SOURCE " + name + " code_parent=" + parent.getFullName());
                    }
                    parent.unload();
                }
                System.out.println("BAIZ_PROGRESS " + (i - 1) + " " + total);
            }
            if (missing != 0 || jadx.getErrorsCount() != 0) System.exit(2);
        }
    }
}
