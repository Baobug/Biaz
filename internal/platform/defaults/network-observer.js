// Passive observers only: no TLS unpinning, request mutation or body consumption.
Java.perform(function () {
  function emit(x) { console.log('BAIZ_OBSERVE:' + JSON.stringify(x)); }
  let installed = 0;
  try {
    const URL = Java.use('java.net.URL');
    const open = URL.openConnection.overload();
    open.implementation = function () { const result = open.call(this); emit({Kind:'request', URL:this.toString(), Method:'OBSERVE'}); return result; };
    installed++;
  } catch (_) {}
  try {
    const Builder = Java.use('okhttp3.Request$Builder');
    const build = Builder.build.overload();
    build.implementation = function () { const request = build.call(this); emit({Kind:'request', URL:request.url().toString(), Method:request.method()}); return request; };
    installed++;
  } catch (_) {}
  emit({Kind:installed ? 'ready' : 'unsupported', adapters:installed});
});
