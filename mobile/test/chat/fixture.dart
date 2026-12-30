import 'dart:async';

import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';

import '../../lib/bridge.dart';
import '../../lib/screens/chat_screen.dart';

Json profile(String id, String model, {bool preferred = false}) => {
  'ID': id,
  'Provider': 'mock',
  'Label': '连接$id',
  'CanList': true,
  'Models': [model],
  'Default': preferred,
  'Selected': preferred ? model : '',
};

Json thread(String id, {String active = '', String model = '墨竹'}) => {
  'ID': id,
  'Title': '记录$id',
  'ProfileID': 'A',
  'Model': model,
  'ActiveTurnID': active,
  'Updated': 1798588800,
};

Json turn(String id, String answer, {String status = 'done', int version = 1,
    String issue = ''}) => {
  'ID': id,
  'Text': '问题$id',
  'Answer': answer,
  'Status': status,
  'Issue': issue,
  'Version': version,
  'Created': 1798588800,
};

Json page(List<Json> items, [String next = '']) =>
    {'Threads': items, 'NextCursor': next};

Json snapshot(Json item, List<Json> turns) => {'Thread': item, 'Turns': turns};

class FakeBridge implements AppBridge {
  FakeBridge() {
    addTearDown(() => expect(_unexpected, isEmpty, reason: '出现未约定的请求'));
  }

  final _unexpected = <String>[];

  @override
  final Json state = {
    'User': {'ID': 24},
    'Providers': [
      {'ID': 'mock', 'Kind': 'model'},
      {'ID': 'cloud', 'Kind': 'cloud'},
    ],
    'Profiles': [
      profile('B', '青松'),
      profile('A', '墨竹', preferred: true),
      {...profile('C', '不可用'), 'CanList': false},
      {...profile('D', '云服务'), 'Provider': 'cloud'},
    ],
  };

  final handlers = <String, FutureOr<dynamic> Function(Json)>{
    'chat/list': (_) => page([]),
  };
  final requests = <String, List<Json>>{};
  final notices = <String>[];
  final routes = <String>[];
  int ids = 0;

  List<Json> calls(String path) => requests[path] ?? [];

  @override
  Rpc get api => (path, body) async {
    requests.putIfAbsent(path, () => []).add(Json.of(body));
    final handler = handlers[path];
    if (handler == null) {
      _unexpected.add(path);
      fail('意外接口 $path');
    }
    return handler(body);
  };

  @override
  String newRequestId() => '00000000-0000-4000-8000-${(++ids).toString().padLeft(12, '0')}';

  @override
  void notify(String message) => notices.add(message);

  @override
  void navigate(String page) => routes.add(page);

  @override
  Future<Json> refresh() async => state;
}

Future<void> mount(WidgetTester tester, FakeBridge bridge) async {
  await tester.pumpWidget(MaterialApp(
    theme: ThemeData(splashFactory: InkRipple.splashFactory),
    home: ChatScreen(bridge: bridge),
  ));
  await tester.pump();
}

Future<void> press(WidgetTester tester, Finder finder) async {
  await tester.tap(finder);
  await tester.pump();
  await tester.pump();
}

Future<void> tapIcon(WidgetTester tester, String tooltip) =>
    press(tester, find.byTooltip(tooltip));

Future<void> send(WidgetTester tester, String text) async {
  await tester.enterText(find.byType(TextField), text);
  await tester.pump();
  await tapIcon(tester, '发送');
}

Future<void> openThread(WidgetTester tester, String id) async {
  await tapIcon(tester, '历史对话');
  await press(tester, find.text('记录$id'));
}
