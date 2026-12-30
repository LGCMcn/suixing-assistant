import 'dart:convert';
import 'package:flutter_test/flutter_test.dart';
import 'package:suixing_assistant/bridge.dart';

void main() {
  test('Only complete shell blocks can be reviewed', () {
    expect(
      shellExamples(
        '~~~bash\necho ok\n~~~\n~~~python\npass\n~~~\n~~~sh\nunfinished',
      ),
      ['echo ok'],
    );
    expect(shellExamples('```sh\r\nprintf hi\r\n```'), ['printf hi']);
    expect(shellExamples('text\n~~~bash\n${"中" * 1400}\n~~~'), isEmpty);
    expect(shellExamples('~~~sh\n\n~~~'), isEmpty);
  });
  test('A long multi-byte result always fits a chat draft', () {
    final draft = analysisDraft('中' * 5000);
    expect(utf8.encode(draft).length, lessThanOrEqualTo(8192));
    expect(draft, endsWith('[已截断]'));
    expect(analysisDraft('hello'), endsWith('hello'));
  });
}
