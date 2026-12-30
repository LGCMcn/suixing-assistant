import 'dart:convert';
import 'dart:io';

import 'package:flutter_test/flutter_test.dart';
import 'package:suixing_assistant/bridge.dart';

typedef Respond = Future<dynamic> Function(HttpRequest request, Json body);

Future<String> listen(Respond respond) async {
  final server = await HttpServer.bind(InternetAddress.loopbackIPv4, 0);
  addTearDown(() => server.close(force: true));
  server.listen((req) async {
    final response = req.response;
    try {
      response.headers.contentType = ContentType.json;
      final body = jsonDecode(await req.cast<List<int>>().transform(utf8.decoder).join()) as Json;
      final data = await respond(req, body);
      response.write(jsonEncode(data));
    } finally {
      await response.close();
    }
  });
  return 'http://127.0.0.1:${server.port}';
}

void issue(HttpRequest request, String value, {int seconds = 43200}) {
  request.response.cookies.add(
    Cookie('sui_sid', value)
      ..path = '/'
      ..httpOnly = true
      ..maxAge = seconds
      ..sameSite = SameSite.strict,
  );
}

Json snapshot({bool signedIn = false, int id = 1}) => {
  'Setup': false,
  'Mode': 'invite',
  'Providers': [],
  'User': signedIn
      ? {'ID': id, 'Name': '模拟用户', 'Admin': false, 'Disabled': false}
      : null,
  if (signedIn) 'Profiles': [
    {'ID': 'test-profile'},
  ],
};

Matcher status(int code) =>
    isA<ApiException>().having((e) => e.status, 'status', code);
