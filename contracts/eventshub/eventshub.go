// Code generated - DO NOT EDIT.
// This file is a generated binding and any manual changes will be lost.

package eventshub

import (
	"errors"
	"math/big"
	"strings"

	ethereum "github.com/ethereum/go-ethereum"
	"github.com/ethereum/go-ethereum/accounts/abi"
	"github.com/ethereum/go-ethereum/accounts/abi/bind"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/event"
)

// Reference imports to suppress errors if they are not otherwise used.
var (
	_ = errors.New
	_ = big.NewInt
	_ = strings.NewReader
	_ = ethereum.NotFound
	_ = bind.Bind
	_ = common.Big1
	_ = types.BloomLookup
	_ = event.NewSubscription
	_ = abi.ConvertType
)

// EventshubMetaData contains all meta data concerning the Eventshub contract.
var EventshubMetaData = &bind.MetaData{
	ABI: "[{\"type\":\"event\",\"name\":\"StakeMigrated\",\"inputs\":[{\"name\":\"validatorId\",\"type\":\"uint256\",\"indexed\":true,\"internalType\":\"uint256\"},{\"name\":\"nonce\",\"type\":\"uint256\",\"indexed\":true,\"internalType\":\"uint256\"},{\"name\":\"amount\",\"type\":\"uint256\",\"indexed\":false,\"internalType\":\"uint256\"},{\"name\":\"migrationId\",\"type\":\"uint256\",\"indexed\":false,\"internalType\":\"uint256\"},{\"name\":\"delegator\",\"type\":\"address\",\"indexed\":true,\"internalType\":\"address\"}],\"anonymous\":false},{\"type\":\"event\",\"name\":\"ValidatorMigrated\",\"inputs\":[{\"name\":\"validatorId\",\"type\":\"uint256\",\"indexed\":true,\"internalType\":\"uint256\"},{\"name\":\"nonce\",\"type\":\"uint256\",\"indexed\":true,\"internalType\":\"uint256\"},{\"name\":\"amount\",\"type\":\"uint256\",\"indexed\":false,\"internalType\":\"uint256\"},{\"name\":\"migrationId\",\"type\":\"uint256\",\"indexed\":false,\"internalType\":\"uint256\"},{\"name\":\"polygonOwner\",\"type\":\"address\",\"indexed\":true,\"internalType\":\"address\"}],\"anonymous\":false}]",
}

// EventshubABI is the input ABI used to generate the binding from.
// Deprecated: Use EventshubMetaData.ABI instead.
var EventshubABI = EventshubMetaData.ABI

// Eventshub is an auto generated Go binding around an Ethereum contract.
type Eventshub struct {
	EventshubCaller     // Read-only binding to the contract
	EventshubTransactor // Write-only binding to the contract
	EventshubFilterer   // Log filterer for contract events
}

// EventshubCaller is an auto generated read-only Go binding around an Ethereum contract.
type EventshubCaller struct {
	contract *bind.BoundContract // Generic contract wrapper for the low level calls
}

// EventshubTransactor is an auto generated write-only Go binding around an Ethereum contract.
type EventshubTransactor struct {
	contract *bind.BoundContract // Generic contract wrapper for the low level calls
}

// EventshubFilterer is an auto generated log filtering Go binding around an Ethereum contract events.
type EventshubFilterer struct {
	contract *bind.BoundContract // Generic contract wrapper for the low level calls
}

// EventshubSession is an auto generated Go binding around an Ethereum contract,
// with pre-set call and transact options.
type EventshubSession struct {
	Contract     *Eventshub        // Generic contract binding to set the session for
	CallOpts     bind.CallOpts     // Call options to use throughout this session
	TransactOpts bind.TransactOpts // Transaction auth options to use throughout this session
}

// EventshubCallerSession is an auto generated read-only Go binding around an Ethereum contract,
// with pre-set call options.
type EventshubCallerSession struct {
	Contract *EventshubCaller // Generic contract caller binding to set the session for
	CallOpts bind.CallOpts    // Call options to use throughout this session
}

// EventshubTransactorSession is an auto generated write-only Go binding around an Ethereum contract,
// with pre-set transact options.
type EventshubTransactorSession struct {
	Contract     *EventshubTransactor // Generic contract transactor binding to set the session for
	TransactOpts bind.TransactOpts    // Transaction auth options to use throughout this session
}

// EventshubRaw is an auto generated low-level Go binding around an Ethereum contract.
type EventshubRaw struct {
	Contract *Eventshub // Generic contract binding to access the raw methods on
}

// EventshubCallerRaw is an auto generated low-level read-only Go binding around an Ethereum contract.
type EventshubCallerRaw struct {
	Contract *EventshubCaller // Generic read-only contract binding to access the raw methods on
}

// EventshubTransactorRaw is an auto generated low-level write-only Go binding around an Ethereum contract.
type EventshubTransactorRaw struct {
	Contract *EventshubTransactor // Generic write-only contract binding to access the raw methods on
}

// NewEventshub creates a new instance of Eventshub, bound to a specific deployed contract.
func NewEventshub(address common.Address, backend bind.ContractBackend) (*Eventshub, error) {
	contract, err := bindEventshub(address, backend, backend, backend)
	if err != nil {
		return nil, err
	}
	return &Eventshub{EventshubCaller: EventshubCaller{contract: contract}, EventshubTransactor: EventshubTransactor{contract: contract}, EventshubFilterer: EventshubFilterer{contract: contract}}, nil
}

// NewEventshubCaller creates a new read-only instance of Eventshub, bound to a specific deployed contract.
func NewEventshubCaller(address common.Address, caller bind.ContractCaller) (*EventshubCaller, error) {
	contract, err := bindEventshub(address, caller, nil, nil)
	if err != nil {
		return nil, err
	}
	return &EventshubCaller{contract: contract}, nil
}

// NewEventshubTransactor creates a new write-only instance of Eventshub, bound to a specific deployed contract.
func NewEventshubTransactor(address common.Address, transactor bind.ContractTransactor) (*EventshubTransactor, error) {
	contract, err := bindEventshub(address, nil, transactor, nil)
	if err != nil {
		return nil, err
	}
	return &EventshubTransactor{contract: contract}, nil
}

// NewEventshubFilterer creates a new log filterer instance of Eventshub, bound to a specific deployed contract.
func NewEventshubFilterer(address common.Address, filterer bind.ContractFilterer) (*EventshubFilterer, error) {
	contract, err := bindEventshub(address, nil, nil, filterer)
	if err != nil {
		return nil, err
	}
	return &EventshubFilterer{contract: contract}, nil
}

// bindEventshub binds a generic wrapper to an already deployed contract.
func bindEventshub(address common.Address, caller bind.ContractCaller, transactor bind.ContractTransactor, filterer bind.ContractFilterer) (*bind.BoundContract, error) {
	parsed, err := EventshubMetaData.GetAbi()
	if err != nil {
		return nil, err
	}
	return bind.NewBoundContract(address, *parsed, caller, transactor, filterer), nil
}

// Call invokes the (constant) contract method with params as input values and
// sets the output to result. The result type might be a single field for simple
// returns, a slice of interfaces for anonymous returns and a struct for named
// returns.
func (_Eventshub *EventshubRaw) Call(opts *bind.CallOpts, result *[]interface{}, method string, params ...interface{}) error {
	return _Eventshub.Contract.EventshubCaller.contract.Call(opts, result, method, params...)
}

// Transfer initiates a plain transaction to move funds to the contract, calling
// its default method if one is available.
func (_Eventshub *EventshubRaw) Transfer(opts *bind.TransactOpts) (*types.Transaction, error) {
	return _Eventshub.Contract.EventshubTransactor.contract.Transfer(opts)
}

// Transact invokes the (paid) contract method with params as input values.
func (_Eventshub *EventshubRaw) Transact(opts *bind.TransactOpts, method string, params ...interface{}) (*types.Transaction, error) {
	return _Eventshub.Contract.EventshubTransactor.contract.Transact(opts, method, params...)
}

// Call invokes the (constant) contract method with params as input values and
// sets the output to result. The result type might be a single field for simple
// returns, a slice of interfaces for anonymous returns and a struct for named
// returns.
func (_Eventshub *EventshubCallerRaw) Call(opts *bind.CallOpts, result *[]interface{}, method string, params ...interface{}) error {
	return _Eventshub.Contract.contract.Call(opts, result, method, params...)
}

// Transfer initiates a plain transaction to move funds to the contract, calling
// its default method if one is available.
func (_Eventshub *EventshubTransactorRaw) Transfer(opts *bind.TransactOpts) (*types.Transaction, error) {
	return _Eventshub.Contract.contract.Transfer(opts)
}

// Transact invokes the (paid) contract method with params as input values.
func (_Eventshub *EventshubTransactorRaw) Transact(opts *bind.TransactOpts, method string, params ...interface{}) (*types.Transaction, error) {
	return _Eventshub.Contract.contract.Transact(opts, method, params...)
}

// EventshubStakeMigratedIterator is returned from FilterStakeMigrated and is used to iterate over the raw logs and unpacked data for StakeMigrated events raised by the Eventshub contract.
type EventshubStakeMigratedIterator struct {
	Event *EventshubStakeMigrated // Event containing the contract specifics and raw log

	contract *bind.BoundContract // Generic contract to use for unpacking event data
	event    string              // Event name to use for unpacking event data

	logs chan types.Log        // Log channel receiving the found contract events
	sub  ethereum.Subscription // Subscription for errors, completion and termination
	done bool                  // Whether the subscription completed delivering logs
	fail error                 // Occurred error to stop iteration
}

// Next advances the iterator to the subsequent event, returning whether there
// are any more events found. In case of a retrieval or parsing error, false is
// returned and Error() can be queried for the exact failure.
func (it *EventshubStakeMigratedIterator) Next() bool {
	// If the iterator failed, stop iterating
	if it.fail != nil {
		return false
	}
	// If the iterator completed, deliver directly whatever's available
	if it.done {
		select {
		case log := <-it.logs:
			it.Event = new(EventshubStakeMigrated)
			if err := it.contract.UnpackLog(it.Event, it.event, log); err != nil {
				it.fail = err
				return false
			}
			it.Event.Raw = log
			return true

		default:
			return false
		}
	}
	// Iterator still in progress, wait for either a data or an error event
	select {
	case log := <-it.logs:
		it.Event = new(EventshubStakeMigrated)
		if err := it.contract.UnpackLog(it.Event, it.event, log); err != nil {
			it.fail = err
			return false
		}
		it.Event.Raw = log
		return true

	case err := <-it.sub.Err():
		it.done = true
		it.fail = err
		return it.Next()
	}
}

// Error returns any retrieval or parsing error occurred during filtering.
func (it *EventshubStakeMigratedIterator) Error() error {
	return it.fail
}

// Close terminates the iteration process, releasing any pending underlying
// resources.
func (it *EventshubStakeMigratedIterator) Close() error {
	it.sub.Unsubscribe()
	return nil
}

// EventshubStakeMigrated represents a StakeMigrated event raised by the Eventshub contract.
type EventshubStakeMigrated struct {
	ValidatorId *big.Int
	Nonce       *big.Int
	Amount      *big.Int
	MigrationId *big.Int
	Delegator   common.Address
	Raw         types.Log // Blockchain specific contextual infos
}

// FilterStakeMigrated is a free log retrieval operation binding the contract event 0xc47be4f16c0d7465d13d1496fc28710e94872e8fc14da60d2d139abc4cef4386.
//
// Solidity: event StakeMigrated(uint256 indexed validatorId, uint256 indexed nonce, uint256 amount, uint256 migrationId, address indexed delegator)
func (_Eventshub *EventshubFilterer) FilterStakeMigrated(opts *bind.FilterOpts, validatorId []*big.Int, nonce []*big.Int, delegator []common.Address) (*EventshubStakeMigratedIterator, error) {

	var validatorIdRule []interface{}
	for _, validatorIdItem := range validatorId {
		validatorIdRule = append(validatorIdRule, validatorIdItem)
	}
	var nonceRule []interface{}
	for _, nonceItem := range nonce {
		nonceRule = append(nonceRule, nonceItem)
	}

	var delegatorRule []interface{}
	for _, delegatorItem := range delegator {
		delegatorRule = append(delegatorRule, delegatorItem)
	}

	logs, sub, err := _Eventshub.contract.FilterLogs(opts, "StakeMigrated", validatorIdRule, nonceRule, delegatorRule)
	if err != nil {
		return nil, err
	}
	return &EventshubStakeMigratedIterator{contract: _Eventshub.contract, event: "StakeMigrated", logs: logs, sub: sub}, nil
}

// WatchStakeMigrated is a free log subscription operation binding the contract event 0xc47be4f16c0d7465d13d1496fc28710e94872e8fc14da60d2d139abc4cef4386.
//
// Solidity: event StakeMigrated(uint256 indexed validatorId, uint256 indexed nonce, uint256 amount, uint256 migrationId, address indexed delegator)
func (_Eventshub *EventshubFilterer) WatchStakeMigrated(opts *bind.WatchOpts, sink chan<- *EventshubStakeMigrated, validatorId []*big.Int, nonce []*big.Int, delegator []common.Address) (event.Subscription, error) {

	var validatorIdRule []interface{}
	for _, validatorIdItem := range validatorId {
		validatorIdRule = append(validatorIdRule, validatorIdItem)
	}
	var nonceRule []interface{}
	for _, nonceItem := range nonce {
		nonceRule = append(nonceRule, nonceItem)
	}

	var delegatorRule []interface{}
	for _, delegatorItem := range delegator {
		delegatorRule = append(delegatorRule, delegatorItem)
	}

	logs, sub, err := _Eventshub.contract.WatchLogs(opts, "StakeMigrated", validatorIdRule, nonceRule, delegatorRule)
	if err != nil {
		return nil, err
	}
	return event.NewSubscription(func(quit <-chan struct{}) error {
		defer sub.Unsubscribe()
		for {
			select {
			case log := <-logs:
				// New log arrived, parse the event and forward to the user
				event := new(EventshubStakeMigrated)
				if err := _Eventshub.contract.UnpackLog(event, "StakeMigrated", log); err != nil {
					return err
				}
				event.Raw = log

				select {
				case sink <- event:
				case err := <-sub.Err():
					return err
				case <-quit:
					return nil
				}
			case err := <-sub.Err():
				return err
			case <-quit:
				return nil
			}
		}
	}), nil
}

// ParseStakeMigrated is a log parse operation binding the contract event 0xc47be4f16c0d7465d13d1496fc28710e94872e8fc14da60d2d139abc4cef4386.
//
// Solidity: event StakeMigrated(uint256 indexed validatorId, uint256 indexed nonce, uint256 amount, uint256 migrationId, address indexed delegator)
func (_Eventshub *EventshubFilterer) ParseStakeMigrated(log types.Log) (*EventshubStakeMigrated, error) {
	event := new(EventshubStakeMigrated)
	if err := _Eventshub.contract.UnpackLog(event, "StakeMigrated", log); err != nil {
		return nil, err
	}
	event.Raw = log
	return event, nil
}

// EventshubValidatorMigratedIterator is returned from FilterValidatorMigrated and is used to iterate over the raw logs and unpacked data for ValidatorMigrated events raised by the Eventshub contract.
type EventshubValidatorMigratedIterator struct {
	Event *EventshubValidatorMigrated // Event containing the contract specifics and raw log

	contract *bind.BoundContract // Generic contract to use for unpacking event data
	event    string              // Event name to use for unpacking event data

	logs chan types.Log        // Log channel receiving the found contract events
	sub  ethereum.Subscription // Subscription for errors, completion and termination
	done bool                  // Whether the subscription completed delivering logs
	fail error                 // Occurred error to stop iteration
}

// Next advances the iterator to the subsequent event, returning whether there
// are any more events found. In case of a retrieval or parsing error, false is
// returned and Error() can be queried for the exact failure.
func (it *EventshubValidatorMigratedIterator) Next() bool {
	// If the iterator failed, stop iterating
	if it.fail != nil {
		return false
	}
	// If the iterator completed, deliver directly whatever's available
	if it.done {
		select {
		case log := <-it.logs:
			it.Event = new(EventshubValidatorMigrated)
			if err := it.contract.UnpackLog(it.Event, it.event, log); err != nil {
				it.fail = err
				return false
			}
			it.Event.Raw = log
			return true

		default:
			return false
		}
	}
	// Iterator still in progress, wait for either a data or an error event
	select {
	case log := <-it.logs:
		it.Event = new(EventshubValidatorMigrated)
		if err := it.contract.UnpackLog(it.Event, it.event, log); err != nil {
			it.fail = err
			return false
		}
		it.Event.Raw = log
		return true

	case err := <-it.sub.Err():
		it.done = true
		it.fail = err
		return it.Next()
	}
}

// Error returns any retrieval or parsing error occurred during filtering.
func (it *EventshubValidatorMigratedIterator) Error() error {
	return it.fail
}

// Close terminates the iteration process, releasing any pending underlying
// resources.
func (it *EventshubValidatorMigratedIterator) Close() error {
	it.sub.Unsubscribe()
	return nil
}

// EventshubValidatorMigrated represents a ValidatorMigrated event raised by the Eventshub contract.
type EventshubValidatorMigrated struct {
	ValidatorId  *big.Int
	Nonce        *big.Int
	Amount       *big.Int
	MigrationId  *big.Int
	PolygonOwner common.Address
	Raw          types.Log // Blockchain specific contextual infos
}

// FilterValidatorMigrated is a free log retrieval operation binding the contract event 0x272ef3879d83dd2aa8c7afe8074db5310f50a7f88ec4c3c662adc2591b14e2dd.
//
// Solidity: event ValidatorMigrated(uint256 indexed validatorId, uint256 indexed nonce, uint256 amount, uint256 migrationId, address indexed polygonOwner)
func (_Eventshub *EventshubFilterer) FilterValidatorMigrated(opts *bind.FilterOpts, validatorId []*big.Int, nonce []*big.Int, polygonOwner []common.Address) (*EventshubValidatorMigratedIterator, error) {

	var validatorIdRule []interface{}
	for _, validatorIdItem := range validatorId {
		validatorIdRule = append(validatorIdRule, validatorIdItem)
	}
	var nonceRule []interface{}
	for _, nonceItem := range nonce {
		nonceRule = append(nonceRule, nonceItem)
	}

	var polygonOwnerRule []interface{}
	for _, polygonOwnerItem := range polygonOwner {
		polygonOwnerRule = append(polygonOwnerRule, polygonOwnerItem)
	}

	logs, sub, err := _Eventshub.contract.FilterLogs(opts, "ValidatorMigrated", validatorIdRule, nonceRule, polygonOwnerRule)
	if err != nil {
		return nil, err
	}
	return &EventshubValidatorMigratedIterator{contract: _Eventshub.contract, event: "ValidatorMigrated", logs: logs, sub: sub}, nil
}

// WatchValidatorMigrated is a free log subscription operation binding the contract event 0x272ef3879d83dd2aa8c7afe8074db5310f50a7f88ec4c3c662adc2591b14e2dd.
//
// Solidity: event ValidatorMigrated(uint256 indexed validatorId, uint256 indexed nonce, uint256 amount, uint256 migrationId, address indexed polygonOwner)
func (_Eventshub *EventshubFilterer) WatchValidatorMigrated(opts *bind.WatchOpts, sink chan<- *EventshubValidatorMigrated, validatorId []*big.Int, nonce []*big.Int, polygonOwner []common.Address) (event.Subscription, error) {

	var validatorIdRule []interface{}
	for _, validatorIdItem := range validatorId {
		validatorIdRule = append(validatorIdRule, validatorIdItem)
	}
	var nonceRule []interface{}
	for _, nonceItem := range nonce {
		nonceRule = append(nonceRule, nonceItem)
	}

	var polygonOwnerRule []interface{}
	for _, polygonOwnerItem := range polygonOwner {
		polygonOwnerRule = append(polygonOwnerRule, polygonOwnerItem)
	}

	logs, sub, err := _Eventshub.contract.WatchLogs(opts, "ValidatorMigrated", validatorIdRule, nonceRule, polygonOwnerRule)
	if err != nil {
		return nil, err
	}
	return event.NewSubscription(func(quit <-chan struct{}) error {
		defer sub.Unsubscribe()
		for {
			select {
			case log := <-logs:
				// New log arrived, parse the event and forward to the user
				event := new(EventshubValidatorMigrated)
				if err := _Eventshub.contract.UnpackLog(event, "ValidatorMigrated", log); err != nil {
					return err
				}
				event.Raw = log

				select {
				case sink <- event:
				case err := <-sub.Err():
					return err
				case <-quit:
					return nil
				}
			case err := <-sub.Err():
				return err
			case <-quit:
				return nil
			}
		}
	}), nil
}

// ParseValidatorMigrated is a log parse operation binding the contract event 0x272ef3879d83dd2aa8c7afe8074db5310f50a7f88ec4c3c662adc2591b14e2dd.
//
// Solidity: event ValidatorMigrated(uint256 indexed validatorId, uint256 indexed nonce, uint256 amount, uint256 migrationId, address indexed polygonOwner)
func (_Eventshub *EventshubFilterer) ParseValidatorMigrated(log types.Log) (*EventshubValidatorMigrated, error) {
	event := new(EventshubValidatorMigrated)
	if err := _Eventshub.contract.UnpackLog(event, "ValidatorMigrated", log); err != nil {
		return nil, err
	}
	event.Raw = log
	return event, nil
}
